// Package jira is a small REST client for Atlassian Jira, covering the
// operations exposed as MCP tools: searching, reading, creating, updating,
// transitioning, commenting and ranking issues, plus listing projects.
//
// It supports both Jira Cloud (api/3, Basic auth with email + API token) and
// Jira Server/Data Center (api/2, Bearer auth with a Personal Access Token).
package jira

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"jira-mcp/pkg/jsonvalue"
)

// Deployment selects which flavor of the Jira REST API to talk to.
type Deployment string

const (
	DeploymentCloud  Deployment = "cloud"  // api/3, email + API token, Basic auth
	DeploymentServer Deployment = "server" // api/2, Personal Access Token, Bearer auth
)

// Config holds everything needed to reach and authenticate against a Jira
// instance. Populate it from environment variables (see main.go).
type Config struct {
	// BaseURL is the site root, e.g. "https://yourcompany.atlassian.net"
	// or "https://jira.yourcompany.com". No trailing slash.
	BaseURL string

	// Deployment picks the API family. Defaults to DeploymentCloud.
	Deployment Deployment

	// Cloud auth: Basic, base64(Email:APIToken).
	Email    string
	APIToken string

	// Server/Data Center auth: Bearer PersonalAccessToken.
	PersonalAccessToken string

	// Cloud OAuth access token. When set, it takes precedence over Basic auth.
	BearerToken string
}

func (c Config) apiVersion() string {
	if c.Deployment == DeploymentServer {
		return "2"
	}
	return "3"
}

// Client is a thin, synchronous wrapper around net/http for the Jira REST API.
type Client struct {
	ctx  context.Context
	cfg  Config
	http *http.Client
}

func NewClient(cfg Config) *Client {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.Deployment == "" {
		cfg.Deployment = DeploymentCloud
	}
	return &Client{
		ctx:  context.Background(),
		cfg:  cfg,
		http: &http.Client{Timeout: 30 * time.Second},
	}
}

// WithContext returns a request-local copy sharing the HTTP connection pool.
func (c Client) WithContext(ctx context.Context) *Client {
	c.ctx = ctx
	return &c
}

// APIError represents a non-2xx response from Jira, with the response body
// (which Jira usually populates with errorMessages/errors) preserved so the
// caller can relay something actionable back to the model.
type APIError struct {
	RetryAfter string
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	hint := ""
	if e.StatusCode == 429 && e.RetryAfter != "" {
		hint = " (Retry-After: " + e.RetryAfter + ")"
	}
	return fmt.Sprintf("jira retornou HTTP %d%s: %s", e.StatusCode, hint, e.Body)
}

func (e *APIError) HTTPStatus() int { return e.StatusCode }

// doJSON issues an HTTP request with an optional JSON body and decodes a
// JSON response into out (if out is non-nil and the response has a body).
func (c *Client) doJSON(method, path string, query url.Values, body interface{}, out interface{}) error {
	_, err := c.doJSONStatus(method, path, query, body, out)
	return err
}

func (c *Client) doJSONStatus(method, path string, query url.Values, body interface{}, out interface{}) (int, error) {
	if c.cfg.BaseURL == "" {
		return 0, fmt.Errorf("jira base URL is not configured (set JIRA_BASE_URL)")
	}

	full := c.cfg.BaseURL + path
	if len(query) > 0 {
		full += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("encoding request body: %w", err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(c.ctx, method, full, reader)
	if err != nil {
		return 0, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := c.authenticate(req); err != nil {
		return 0, err
	}

	resp, err := readWithRetry(c.http, req, method == http.MethodGet || path == c.apiPath("/search/jql"))
	if err != nil {
		return 0, fmt.Errorf("calling jira: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, fmt.Errorf("reading jira response: %w", err)
	}

	if resp.StatusCode >= 300 {
		return resp.StatusCode, &APIError{StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"), Body: string(respBody)}
	}

	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return resp.StatusCode, fmt.Errorf("decoding jira response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

func (c *Client) authenticate(req *http.Request) error {
	switch c.cfg.Deployment {
	case DeploymentServer:
		if c.cfg.PersonalAccessToken == "" {
			return fmt.Errorf("JIRA_PERSONAL_ACCESS_TOKEN is required for server/data-center deployment")
		}
		req.Header.Set("Authorization", "Bearer "+c.cfg.PersonalAccessToken)
	default:
		if c.cfg.BearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+c.cfg.BearerToken)
			return nil
		}
		if c.cfg.Email == "" || c.cfg.APIToken == "" {
			return fmt.Errorf("JIRA_EMAIL and JIRA_API_TOKEN are required for cloud deployment")
		}
		token := base64.StdEncoding.EncodeToString([]byte(c.cfg.Email + ":" + c.cfg.APIToken))
		req.Header.Set("Authorization", "Basic "+token)
	}
	return nil
}

func (c *Client) apiPath(suffix string) string {
	return "/rest/api/" + c.cfg.apiVersion() + suffix
}

// BaseURL returns the configured Jira site root (no trailing slash), useful
// for building human-facing links such as issue browse URLs.
func (c *Client) BaseURL() string {
	return c.cfg.BaseURL
}

// Deployment returns the configured Jira deployment type.
func (c *Client) Deployment() Deployment {
	return c.cfg.Deployment
}

// BrowseURL returns the web UI link for a given issue key.
func (c *Client) BrowseURL(issueKey string) string {
	if c.cfg.BaseURL == "" {
		return issueKey
	}
	return c.cfg.BaseURL + "/browse/" + issueKey
}

// --- Data types ---

type Issue struct {
	ID     string                 `json:"id"`
	Key    string                 `json:"key"`
	Self   string                 `json:"self,omitempty"`
	Fields map[string]interface{} `json:"fields,omitempty"`
}

type LinkedIssue struct {
	ID     string                 `json:"id"`
	Key    string                 `json:"key"`
	Fields map[string]interface{} `json:"fields,omitempty"`
}

type IssueLinkType struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Inward  string `json:"inward"`
	Outward string `json:"outward"`
}

type IssueLink struct {
	ID           string        `json:"id"`
	Type         IssueLinkType `json:"type"`
	InwardIssue  LinkedIssue   `json:"inwardIssue"`
	OutwardIssue LinkedIssue   `json:"outwardIssue"`
}

type issueLinkTypesResponse struct {
	IssueLinkTypes []IssueLinkType `json:"issueLinkTypes"`
}

type CreateIssueLinkInput struct {
	LinkType     string
	InwardIssue  string
	OutwardIssue string
	Comment      string
}

type FieldMetadata struct {
	FieldID         string                 `json:"fieldId,omitempty"`
	Required        bool                   `json:"required"`
	Schema          map[string]interface{} `json:"schema,omitempty"`
	Name            string                 `json:"name"`
	Key             string                 `json:"key"`
	Operations      []string               `json:"operations,omitempty"`
	AllowedValues   []interface{}          `json:"allowedValues,omitempty"`
	HasDefaultValue bool                   `json:"hasDefaultValue,omitempty"`
	DefaultValue    interface{}            `json:"defaultValue,omitempty"`
}

type EditMetadata struct {
	Fields map[string]FieldMetadata `json:"fields"`
}

type CreateMetadata struct {
	Projects []CreateMetadataProject `json:"projects"`
}

type CreateMetadataProject struct {
	Key        string               `json:"key"`
	IssueTypes []CreateMetadataType `json:"issuetypes"`
}

type CreateMetadataType struct {
	ID     string                   `json:"id"`
	Name   string                   `json:"name"`
	Fields map[string]FieldMetadata `json:"fields"`
}

type CreateMetadataIssueTypesPage struct {
	IssueTypes []CreateMetadataType `json:"issueTypes"`
	StartAt    int                  `json:"startAt"`
	MaxResults int                  `json:"maxResults"`
	Total      int                  `json:"total"`
}

type CreateMetadataFieldsPage struct {
	Fields     []FieldMetadata `json:"fields"`
	StartAt    int             `json:"startAt"`
	MaxResults int             `json:"maxResults"`
	Total      int             `json:"total"`
}

type CreateMetadataResolution struct {
	ProjectID   string
	IssueTypeID string
	Fields      map[string]FieldMetadata
}

type IssueHierarchy struct {
	IssueKey  string `json:"issueKey"`
	ParentKey string `json:"parentKey,omitempty"`
	EpicKey   string `json:"epicKey,omitempty"`
	EpicField string `json:"epicField,omitempty"`
}

type SearchResult struct {
	// Populated on Jira Server/Data Center (api/2 classic search).
	StartAt    int `json:"startAt,omitempty"`
	MaxResults int `json:"maxResults,omitempty"`
	Total      int `json:"total,omitempty"`

	// Populated on Jira Cloud (api/3 enhanced JQL search).
	NextPageToken string `json:"nextPageToken,omitempty"`
	IsLast        bool   `json:"isLast,omitempty"`

	Issues []Issue `json:"issues"`
}

type Project struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

type Transition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	To   struct {
		Name string `json:"name"`
	} `json:"to"`
}

type Comment struct {
	ID           string      `json:"id"`
	Self         string      `json:"self,omitempty"`
	Body         interface{} `json:"body"`
	Created      string      `json:"created,omitempty"`
	Updated      string      `json:"updated,omitempty"`
	Author       CommentUser `json:"author,omitempty"`
	UpdateAuthor CommentUser `json:"updateAuthor,omitempty"`
}

type CommentUser struct {
	DisplayName string `json:"displayName,omitempty"`
	AccountID   string `json:"accountId,omitempty"`
	Name        string `json:"name,omitempty"`
}

type CommentsPage struct {
	Comments   []Comment `json:"comments"`
	StartAt    int       `json:"startAt,omitempty"`
	MaxResults int       `json:"maxResults,omitempty"`
	Total      int       `json:"total,omitempty"`
}

type RankResult struct {
	BoardID       int
	IssueKey      string
	Position      int
	Total         int
	PreviousIssue string
	NextIssue     string
}

type transitionsResponse struct {
	Transitions []Transition `json:"transitions"`
}

// --- Operations ---

// SearchIssues runs a JQL query. On Cloud it uses the enhanced JQL search
// endpoint (POST /search/jql) with token-based pagination, since the classic
// /search endpoint was removed by Atlassian in 2025. On Server/Data Center it
// uses the still-current classic GET /search endpoint with startAt paging.
func (c *Client) SearchIssues(jql string, maxResults int, fields []string, pageToken string, startAt int) (*SearchResult, error) {
	if maxResults <= 0 {
		maxResults = 25
	}

	if startAt < 0 || (startAt != 0 && c.cfg.Deployment != DeploymentServer) || (pageToken != "" && c.cfg.Deployment == DeploymentServer) {
		return nil, fmt.Errorf("use start_at não negativo no Data Center e page_token no Cloud")
	}
	if c.cfg.Deployment == DeploymentServer {
		q := url.Values{}
		q.Set("startAt", strconv.Itoa(startAt))
		q.Set("jql", jql)
		q.Set("maxResults", strconv.Itoa(maxResults))
		if len(fields) > 0 {
			q.Set("fields", strings.Join(fields, ","))
		}
		var out SearchResult
		if err := c.doJSON(http.MethodGet, c.apiPath("/search"), q, nil, &out); err != nil {
			return nil, err
		}
		return &out, nil
	}

	body := map[string]interface{}{
		"jql":        jql,
		"maxResults": maxResults,
	}
	if len(fields) > 0 {
		body["fields"] = fields
	}
	if pageToken != "" {
		body["nextPageToken"] = pageToken
	}
	var out SearchResult
	if err := c.doJSON(http.MethodPost, c.apiPath("/search/jql"), nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetIssue fetches a single issue by key or ID (e.g. "PROJ-123").
func (c *Client) GetIssue(issueKey string, fields []string, expand []string) (*Issue, error) {
	q := url.Values{}
	if len(fields) > 0 {
		q.Set("fields", strings.Join(fields, ","))
	}
	if len(expand) > 0 {
		q.Set("expand", strings.Join(expand, ","))
	}
	var out Issue
	if err := c.doJSON(http.MethodGet, c.apiPath("/issue/"+url.PathEscape(issueKey)), q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetFieldMetadata returns the fields available for editing an issue, including
// custom field names, schemas, allowed values, and supported operations.
func (c *Client) GetFieldMetadata(issueKey string) (*EditMetadata, error) {
	var out EditMetadata
	path := c.apiPath("/issue/" + url.PathEscape(issueKey) + "/editmeta")
	if err := c.doJSON(http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetCreateMetadata returns fields allowed for a project and issue type.
func (c *Client) GetCreateMetadata(projectKey, issueType string) (map[string]FieldMetadata, error) {
	if c.cfg.Deployment != DeploymentServer {
		resolution, err := c.ResolveCreateMetadata(projectKey, issueType)
		if err != nil {
			return nil, err
		}
		return resolution.Fields, nil
	}
	q := url.Values{}
	q.Set("projectKeys", projectKey)
	q.Set("issuetypeNames", issueType)
	q.Set("expand", "projects.issuetypes.fields")
	var out CreateMetadata
	if err := c.doJSON(http.MethodGet, c.apiPath("/issue/createmeta"), q, nil, &out); err != nil {
		return nil, err
	}
	for _, project := range out.Projects {
		if !strings.EqualFold(project.Key, projectKey) {
			continue
		}
		for _, issueTypeMetadata := range project.IssueTypes {
			if strings.EqualFold(issueTypeMetadata.Name, issueType) || issueTypeMetadata.ID == issueType {
				return issueTypeMetadata.Fields, nil
			}
		}
	}
	return nil, fmt.Errorf("no create metadata found for project %s and issue type %s", projectKey, issueType)
}

// ResolveCreateMetadata resolves the project, issue type, and fields allowed
// for creation. Cloud uses the current project-scoped paginated endpoints.
func (c *Client) ResolveCreateMetadata(projectKey, issueType string) (*CreateMetadataResolution, error) {
	project, err := c.GetProject(projectKey)
	if err != nil {
		return nil, fmt.Errorf("get project %s: %w", projectKey, err)
	}

	var issueTypeMetadata *CreateMetadataType
	for startAt := 0; ; {
		q := url.Values{}
		q.Set("startAt", strconv.Itoa(startAt))
		q.Set("maxResults", "200")
		var page CreateMetadataIssueTypesPage
		path := c.apiPath("/issue/createmeta/" + url.PathEscape(project.ID) + "/issuetypes")
		if err := c.doJSON(http.MethodGet, path, q, nil, &page); err != nil {
			return nil, fmt.Errorf("get issue types for project %s: %w", projectKey, err)
		}
		for i := range page.IssueTypes {
			candidate := &page.IssueTypes[i]
			if candidate.ID == issueType || strings.EqualFold(candidate.Name, issueType) {
				issueTypeMetadata = candidate
				break
			}
		}
		if issueTypeMetadata != nil || len(page.IssueTypes) == 0 || page.StartAt+len(page.IssueTypes) >= page.Total {
			break
		}
		startAt = page.StartAt + len(page.IssueTypes)
	}
	if issueTypeMetadata == nil {
		return nil, fmt.Errorf("no create metadata found for project %s and issue type %s", projectKey, issueType)
	}

	fields := make(map[string]FieldMetadata)
	for startAt := 0; ; {
		q := url.Values{}
		q.Set("startAt", strconv.Itoa(startAt))
		q.Set("maxResults", "200")
		var page CreateMetadataFieldsPage
		path := c.apiPath("/issue/createmeta/" + url.PathEscape(project.ID) + "/issuetypes/" + url.PathEscape(issueTypeMetadata.ID))
		if err := c.doJSON(http.MethodGet, path, q, nil, &page); err != nil {
			return nil, fmt.Errorf("get create fields for project %s and issue type %s: %w", projectKey, issueType, err)
		}
		for _, field := range page.Fields {
			key := field.Key
			if key == "" {
				key = field.FieldID
			}
			if key != "" {
				fields[key] = field
			}
		}
		if len(page.Fields) == 0 || page.StartAt+len(page.Fields) >= page.Total {
			break
		}
		startAt = page.StartAt + len(page.Fields)
	}

	return &CreateMetadataResolution{
		ProjectID:   project.ID,
		IssueTypeID: issueTypeMetadata.ID,
		Fields:      fields,
	}, nil
}

// SetIssueEpic associates an issue with an Epic using the hierarchy mechanism
// supported by the Jira project: parent first, then the legacy Epic Link field.
func (c *Client) SetIssueEpic(issueKey, epicKey string) error {
	if strings.TrimSpace(issueKey) == "" || strings.TrimSpace(epicKey) == "" {
		return fmt.Errorf("issue key and epic key are required")
	}
	epic, err := c.GetIssue(epicKey, []string{"issuetype"}, nil)
	if err != nil {
		return fmt.Errorf("verify epic %s: %w", epicKey, err)
	}
	if !isEpicType(epic.Fields["issuetype"]) {
		return fmt.Errorf("issue %s is not an Epic", epicKey)
	}
	metadata, err := c.GetFieldMetadata(issueKey)
	if err != nil {
		return fmt.Errorf("get editable metadata for %s: %w", issueKey, err)
	}
	if field, ok := metadata.Fields["parent"]; ok && supportsSet(field) {
		return c.UpdateIssue(issueKey, map[string]interface{}{"parent": map[string]string{"key": epicKey}})
	}
	for key, field := range metadata.Fields {
		if strings.Contains(strings.ToLower(field.Name), "epic link") && supportsSet(field) {
			return c.UpdateIssue(issueKey, map[string]interface{}{key: epicKey})
		}
	}
	return fmt.Errorf("issue %s has no editable parent or Epic Link field", issueKey)
}

// SetIssueParent links an issue to a parent, using the legacy Epic Link only
// when parent is unavailable and the requested parent is an Epic.
func (c *Client) SetIssueParent(issueKey, parentKey string) error {
	if strings.TrimSpace(issueKey) == "" || strings.TrimSpace(parentKey) == "" {
		return fmt.Errorf("issue key and parent key are required")
	}
	metadata, err := c.GetFieldMetadata(issueKey)
	if err != nil {
		return err
	}
	if field, ok := metadata.Fields["parent"]; ok && supportsSet(field) {
		return c.UpdateIssue(issueKey, map[string]interface{}{"parent": map[string]string{"key": parentKey}})
	}
	return c.SetIssueEpic(issueKey, parentKey)
}

// UnlinkIssueParent clears the actual parent relationship without deleting the issue.
func (c *Client) UnlinkIssueParent(issueKey string) error {
	if strings.TrimSpace(issueKey) == "" {
		return fmt.Errorf("issue key is required")
	}
	hierarchy, err := c.GetIssueHierarchy(issueKey)
	if err != nil {
		return err
	}
	metadata, err := c.GetFieldMetadata(issueKey)
	if err != nil {
		return err
	}
	fieldKey := "parent"
	if hierarchy.ParentKey == "" {
		if hierarchy.EpicKey == "" || hierarchy.EpicField == "" {
			return fmt.Errorf("issue %s has no parent relationship", issueKey)
		}
		fieldKey = hierarchy.EpicField
	}
	field, ok := metadata.Fields[fieldKey]
	if !ok || !supportsSet(field) {
		return fmt.Errorf("field %s is not editable", fieldKey)
	}
	return c.UpdateIssue(issueKey, map[string]interface{}{fieldKey: nil})
}

// DeleteIssue deletes only the requested issue. Jira rejects issues with
// subtasks unless the caller handles those explicitly first.
func (c *Client) DeleteIssue(issueKey string) error {
	if strings.TrimSpace(issueKey) == "" {
		return fmt.Errorf("issue key is required")
	}
	return c.doJSON(http.MethodDelete, c.apiPath("/issue/"+url.PathEscape(issueKey)), nil, nil, nil)
}

// GetIssueHierarchy returns the parent and Epic relationship currently visible
// for an issue, supporting both current parent and legacy Epic Link fields.
func (c *Client) GetIssueHierarchy(issueKey string) (*IssueHierarchy, error) {
	metadata, err := c.GetFieldMetadata(issueKey)
	if err != nil {
		return nil, fmt.Errorf("get editable metadata for %s: %w", issueKey, err)
	}
	fields := []string{"parent"}
	var epicField string
	for key, field := range metadata.Fields {
		if strings.Contains(strings.ToLower(field.Name), "epic link") {
			epicField = key
			fields = append(fields, key)
			break
		}
	}
	issue, err := c.GetIssue(issueKey, fields, nil)
	if err != nil {
		return nil, fmt.Errorf("get hierarchy for %s: %w", issueKey, err)
	}
	hierarchy := &IssueHierarchy{IssueKey: issueKey, EpicField: epicField}
	hierarchy.ParentKey = issueKeyFromValue(issue.Fields["parent"])
	if hierarchy.ParentKey != "" {
		hierarchy.EpicKey = hierarchy.ParentKey
	} else if epicField != "" {
		hierarchy.EpicKey = issueKeyFromValue(issue.Fields[epicField])
	}
	return hierarchy, nil
}

func supportsSet(field FieldMetadata) bool {
	for _, operation := range field.Operations {
		if operation == "set" {
			return true
		}
	}
	return false
}

func isEpicType(value interface{}) bool {
	return strings.EqualFold(issueFieldName(value), "epic")
}

func issueFieldName(value interface{}) string {
	if object, ok := value.(map[string]interface{}); ok {
		if name, ok := object["name"].(string); ok {
			return name
		}
	}
	return ""
}

func issueKeyFromValue(value interface{}) string {
	if object, ok := value.(map[string]interface{}); ok {
		if key, ok := object["key"].(string); ok {
			return key
		}
	}
	if key, ok := value.(string); ok {
		return key
	}
	return ""
}

// ListIssueLinks returns all links attached to an issue.
func (c *Client) ListIssueLinks(issueKey string) ([]IssueLink, error) {
	issue, err := c.GetIssue(issueKey, []string{"issuelinks"}, nil)
	if err != nil {
		return nil, err
	}
	raw, ok := issue.Fields["issuelinks"]
	if !ok || raw == nil {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("re-encoding issue links: %w", err)
	}
	var links []IssueLink
	if err := json.Unmarshal(b, &links); err != nil {
		return nil, fmt.Errorf("decoding issue links: %w", err)
	}
	return links, nil
}

// ListIssueLinkTypes returns the formal link types available in this Jira
// instance, including their inward and outward descriptions.
func (c *Client) ListIssueLinkTypes() ([]IssueLinkType, error) {
	var out issueLinkTypesResponse
	if err := c.doJSON(http.MethodGet, c.apiPath("/issueLinkType"), nil, nil, &out); err != nil {
		return nil, err
	}
	return out.IssueLinkTypes, nil
}

// ResolveIssueLinkType resolves a link type by its name or inward/outward
// description against the types enabled in the current Jira instance.
func (c *Client) ResolveIssueLinkType(value string) (string, error) {
	types, err := c.ListIssueLinkTypes()
	if err != nil {
		return "", err
	}
	wanted := strings.ToLower(strings.TrimSpace(value))
	for _, linkType := range types {
		if wanted == strings.ToLower(linkType.Name) || wanted == strings.ToLower(linkType.Inward) || wanted == strings.ToLower(linkType.Outward) {
			return linkType.Name, nil
		}
	}
	return "", fmt.Errorf("issue link type %q is not available; use one of: %s", value, joinIssueLinkTypeNames(types))
}

func joinIssueLinkTypeNames(types []IssueLinkType) string {
	names := make([]string, 0, len(types))
	for _, linkType := range types {
		names = append(names, linkType.Name)
	}
	return strings.Join(names, ", ")
}

// CreateIssueLink creates a directional link between two issues.
func (c *Client) CreateIssueLink(in CreateIssueLinkInput) error {
	body := map[string]interface{}{
		"type":         map[string]string{"name": in.LinkType},
		"inwardIssue":  map[string]string{"key": in.InwardIssue},
		"outwardIssue": map[string]string{"key": in.OutwardIssue},
	}
	if strings.TrimSpace(in.Comment) != "" {
		body["comment"] = map[string]interface{}{"body": c.encodeDescription(in.Comment)}
	}
	return c.doJSON(http.MethodPost, c.apiPath("/issueLink"), nil, body, nil)
}

// GetIssueLink returns one link by its Jira link ID.
func (c *Client) GetIssueLink(linkID string) (*IssueLink, error) {
	var out IssueLink
	if err := c.doJSON(http.MethodGet, c.apiPath("/issueLink/"+url.PathEscape(linkID)), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteIssueLink deletes a link by its Jira link ID.
func (c *Client) DeleteIssueLink(linkID string) error {
	return c.doJSON(http.MethodDelete, c.apiPath("/issueLink/"+url.PathEscape(linkID)), nil, nil, nil)
}

// UpdateIssueLink replaces a link because Jira has no update endpoint for its
// type or direction. The replacement receives a new link ID.
func (c *Client) UpdateIssueLink(linkID string, in CreateIssueLinkInput) error {
	current, err := c.GetIssueLink(linkID)
	if err != nil {
		return err
	}
	if in.LinkType == "" {
		in.LinkType = current.Type.Name
	}
	if in.InwardIssue == "" {
		in.InwardIssue = current.InwardIssue.Key
	}
	if in.OutwardIssue == "" {
		in.OutwardIssue = current.OutwardIssue.Key
	}
	if err := c.DeleteIssueLink(linkID); err != nil {
		return err
	}
	return c.CreateIssueLink(in)
}

// CreateIssueInput describes the fields needed to create a new issue.
// Description is treated as a plain-text string and converted to Atlassian
// Document Format automatically when talking to Cloud (api/3).
type CreateIssueInput struct {
	ProjectKey  string
	ProjectID   string
	IssueType   string
	IssueTypeID string
	Summary     string
	Description string
	// ExtraFields lets callers set any additional Jira field by its API
	// name (e.g. "priority", "labels", "assignee", "customfield_10010").
	ExtraFields map[string]interface{}
}

func (c *Client) CreateIssue(in CreateIssueInput) (*Issue, error) {
	project := map[string]string{"key": in.ProjectKey}
	if in.ProjectID != "" {
		project = map[string]string{"id": in.ProjectID}
	}
	issueType := map[string]string{"name": in.IssueType}
	if in.IssueTypeID != "" {
		issueType = map[string]string{"id": in.IssueTypeID}
	}
	fields := map[string]interface{}{
		"project":   project,
		"summary":   in.Summary,
		"issuetype": issueType,
	}
	if in.Description != "" {
		fields["description"] = c.encodeDescription(in.Description)
	}
	for k, v := range in.ExtraFields {
		fields[k] = v
	}

	body := map[string]interface{}{"fields": fields}
	var out Issue
	if err := c.doJSON(http.MethodPost, c.apiPath("/issue"), nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateIssue applies a partial field update to an existing issue.
func (c *Client) UpdateIssue(issueKey string, fields map[string]interface{}) error {
	if c.cfg.Deployment != DeploymentServer {
		if description, ok := fields["description"].(string); ok {
			fields = copyFields(fields)
			fields["description"] = c.encodeDescription(description)
		}
	}
	body := map[string]interface{}{"fields": fields}
	return c.doJSON(http.MethodPut, c.apiPath("/issue/"+url.PathEscape(issueKey)), nil, body, nil)
}

func copyFields(fields map[string]interface{}) map[string]interface{} {
	copy := make(map[string]interface{}, len(fields))
	for key, value := range fields {
		copy[key] = value
	}
	return copy
}

// ValidateIssueFields checks update fields against the issue's edit metadata
// before a mutation is sent to Jira.
func (c *Client) ValidateIssueFields(issueKey string, fields map[string]interface{}) error {
	metadata, err := c.GetFieldMetadata(issueKey)
	if err != nil {
		return fmt.Errorf("get editable metadata for %s: %w", issueKey, err)
	}
	for key, value := range fields {
		field, ok := metadata.Fields[key]
		if !ok {
			return fmt.Errorf("field %s is not editable for %s", key, issueKey)
		}
		if !supportsSet(field) {
			return fmt.Errorf("field %s (%s) does not support update", key, field.Name)
		}
		if err := jsonvalue.ValidateSchema(value, field.Schema); err != nil {
			name := field.Name
			if name == "" {
				name = key
			}
			return fmt.Errorf("field %s (%s): %w", key, name, err)
		}
	}
	return nil
}

// ValidateCreateFields checks a create payload against project/type metadata.
func (c *Client) ValidateCreateFields(projectKey, issueType string, fields map[string]interface{}) error {
	metadata, err := c.GetCreateMetadata(projectKey, issueType)
	if err != nil {
		return fmt.Errorf("get create metadata: %w", err)
	}
	return validateCreateFields(projectKey, issueType, metadata, fields)
}

// ValidateCreateFieldsAgainstMetadata validates fields using metadata already
// resolved by the caller, avoiding a second request to Jira.
func (c *Client) ValidateCreateFieldsAgainstMetadata(projectKey, issueType string, metadata map[string]FieldMetadata, fields map[string]interface{}) error {
	return validateCreateFields(projectKey, issueType, metadata, fields)
}

func validateCreateFields(projectKey, issueType string, metadata map[string]FieldMetadata, fields map[string]interface{}) error {
	for key, field := range metadata {
		if field.Required {
			if _, ok := fields[key]; !ok {
				return fmt.Errorf("required field %s (%s) is missing", key, field.Name)
			}
		}
	}
	for key, value := range fields {
		field, ok := metadata[key]
		if !ok {
			return fmt.Errorf("field %s is not available for project %s and issue type %s", key, projectKey, issueType)
		}
		if err := jsonvalue.ValidateSchema(value, field.Schema); err != nil {
			name := field.Name
			if name == "" {
				name = key
			}
			return fmt.Errorf("field %s (%s): %w", key, name, err)
		}
	}
	return nil
}

// AddComment posts a plain-text comment to an issue.
func (c *Client) AddComment(issueKey string, comment interface{}) error {
	value, err := c.commentBody(comment)
	if err != nil {
		return err
	}
	body := map[string]interface{}{"body": value}
	return c.doJSON(http.MethodPost, c.apiPath("/issue/"+url.PathEscape(issueKey)+"/comment"), nil, body, nil)
}

// GetComment fetches a comment by issue key and comment ID.
func (c *Client) GetComment(issueKey, commentID string) (*Comment, error) {
	var out Comment
	path := c.apiPath("/issue/" + url.PathEscape(issueKey) + "/comment/" + url.PathEscape(commentID))
	if err := c.doJSON(http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListComments returns one page of comments for an issue.
func (c *Client) ListComments(issueKey string, maxResults, startAt int, orderBy string) (*CommentsPage, error) {
	if maxResults <= 0 {
		maxResults = 50
	}
	if startAt < 0 {
		startAt = 0
	}
	q := url.Values{}
	q.Set("maxResults", strconv.Itoa(maxResults))
	q.Set("startAt", strconv.Itoa(startAt))
	if orderBy != "" {
		q.Set("orderBy", orderBy)
	}
	var out CommentsPage
	path := c.apiPath("/issue/" + url.PathEscape(issueKey) + "/comment")
	if err := c.doJSON(http.MethodGet, path, q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateComment replaces the body of an existing comment.
func (c *Client) UpdateComment(issueKey, commentID string, comment interface{}) (*Comment, error) {
	value, err := c.commentBody(comment)
	if err != nil {
		return nil, err
	}
	body := map[string]interface{}{"body": value}
	var out Comment
	path := c.apiPath("/issue/" + url.PathEscape(issueKey) + "/comment/" + url.PathEscape(commentID))
	if err := c.doJSON(http.MethodPut, path, nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) commentBody(comment interface{}) (interface{}, error) {
	switch value := comment.(type) {
	case string:
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("comment must not be empty")
		}
		return c.encodeDescription(value), nil
	case map[string]interface{}:
		if c.cfg.Deployment == DeploymentServer {
			return nil, fmt.Errorf("ADF comments require Jira Cloud")
		}
		content, ok := value["content"].([]interface{})
		if value["type"] != "doc" || value["version"] != float64(1) || !ok || len(content) == 0 {
			return nil, fmt.Errorf("comment must be an ADF document with type doc, version 1 and nonempty content")
		}
		return value, nil
	default:
		return nil, fmt.Errorf("comment must be text or an ADF document")
	}
}

// ListTransitions returns the workflow transitions currently available for
// an issue (the "to" status names and the IDs needed to perform them).
func (c *Client) ListTransitions(issueKey string) ([]Transition, error) {
	var out transitionsResponse
	if err := c.doJSON(http.MethodGet, c.apiPath("/issue/"+url.PathEscape(issueKey)+"/transitions"), nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Transitions, nil
}

// TransitionIssue moves an issue through its workflow using a transition ID
// obtained from ListTransitions, optionally leaving a comment at the same time.
func (c *Client) TransitionIssue(issueKey, transitionID, comment string) error {
	body := map[string]interface{}{
		"transition": map[string]string{"id": transitionID},
	}
	if comment != "" {
		body["update"] = map[string]interface{}{
			"comment": []map[string]interface{}{
				{"add": map[string]interface{}{"body": c.encodeDescription(comment)}},
			},
		}
	}
	return c.doJSON(http.MethodPost, c.apiPath("/issue/"+url.PathEscape(issueKey)+"/transitions"), nil, body, nil)
}

// ListProjects returns all projects visible to the authenticated user.
func (c *Client) ListProjects() ([]Project, error) {
	var out []Project
	if err := c.doJSON(http.MethodGet, c.apiPath("/project"), nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetProject fetches one project by key or ID.
func (c *Client) GetProject(projectKey string) (*Project, error) {
	var out Project
	path := c.apiPath("/project/" + url.PathEscape(projectKey))
	if err := c.doJSON(http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// User is a Jira user as returned by the user search endpoints. Cloud
// identifies users by AccountID; Server/DC by Name (the username).
type User struct {
	AccountID    string `json:"accountId,omitempty"`
	Name         string `json:"name,omitempty"`
	Key          string `json:"key,omitempty"`
	DisplayName  string `json:"displayName,omitempty"`
	EmailAddress string `json:"emailAddress,omitempty"`
	Active       bool   `json:"active"`
}

// AssignID returns the identifier AssignIssue expects for this user on the
// configured deployment: the accountId on Cloud, the username on Server/DC.
func (c *Client) AssignID(u User) string {
	if c.cfg.Deployment == DeploymentServer {
		return u.Name
	}
	return u.AccountID
}

// userQuery builds the search query for the user endpoints. Cloud matches
// "query" against display name and email; Server/DC only accepts "username",
// which matches username, display name and email.
func (c *Client) userQuery(text string, maxResults int) url.Values {
	q := url.Values{}
	if c.cfg.Deployment == DeploymentServer {
		// Server/DC rejects an empty username; "." matches every user.
		if text == "" {
			text = "."
		}
		q.Set("username", text)
	} else {
		q.Set("query", text)
	}
	if maxResults > 0 {
		q.Set("maxResults", strconv.Itoa(maxResults))
	}
	return q
}

// SearchUsers finds users across the site by display name, email or username.
func (c *Client) SearchUsers(text string, maxResults int) ([]User, error) {
	var out []User
	if err := c.doJSON(http.MethodGet, c.apiPath("/user/search"), c.userQuery(text, maxResults), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// FindAssignableUsers finds the users that can be assigned to an issue. An
// empty text lists every assignable user (up to maxResults).
func (c *Client) FindAssignableUsers(issueKey, text string, maxResults int) ([]User, error) {
	q := c.userQuery(text, maxResults)
	q.Set("issueKey", issueKey)
	var out []User
	if err := c.doJSON(http.MethodGet, c.apiPath("/user/assignable/search"), q, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Myself returns the authenticated user.
func (c *Client) Myself() (*User, error) {
	var out User
	if err := c.doJSON(http.MethodGet, c.apiPath("/myself"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AssignIssue assigns an issue. For Cloud, pass an accountId; for Server/DC,
// pass a username. An empty assignee (or "unassign") removes the assignment.
func (c *Client) AssignIssue(issueKey, assignee string) error {
	key := "accountId"
	if c.cfg.Deployment == DeploymentServer {
		key = "name"
	}
	body := map[string]interface{}{key: assignee}
	if assignee == "" || assignee == "unassign" {
		body[key] = nil
	}
	return c.doJSON(http.MethodPut, c.apiPath("/issue/"+url.PathEscape(issueKey)+"/assignee"), nil, body, nil)
}

// GetIssueRank returns an issue's one-based position in the ordered issues of
// a board. Jira does not expose a portable raw LexoRank value through Agile.
func (c *Client) GetIssueRank(boardID int, issueKey string) (*RankResult, error) {
	const pageSize = 50
	previousKey := ""
	var found *RankResult
	for startAt := 0; ; startAt += pageSize {
		q := url.Values{}
		q.Set("maxResults", strconv.Itoa(pageSize))
		q.Set("startAt", strconv.Itoa(startAt))
		var page SearchResult
		path := c.agilePath("/board/" + strconv.Itoa(boardID) + "/issue")
		if err := c.doJSON(http.MethodGet, path, q, nil, &page); err != nil {
			return nil, err
		}
		if found != nil {
			if len(page.Issues) > 0 {
				found.NextIssue = page.Issues[0].Key
			}
			return found, nil
		}
		for i, issue := range page.Issues {
			if strings.EqualFold(issue.Key, issueKey) || issue.ID == issueKey {
				result := &RankResult{BoardID: boardID, IssueKey: issue.Key, Position: startAt + i + 1, Total: page.Total}
				if i > 0 {
					result.PreviousIssue = page.Issues[i-1].Key
				} else {
					result.PreviousIssue = previousKey
				}
				if i+1 < len(page.Issues) {
					result.NextIssue = page.Issues[i+1].Key
					return result, nil
				}
				found = result
				break
			}
		}
		if len(page.Issues) > 0 {
			previousKey = page.Issues[len(page.Issues)-1].Key
		}
		if len(page.Issues) == 0 || len(page.Issues) < pageSize || (page.Total > 0 && startAt+len(page.Issues) >= page.Total) {
			break
		}
	}
	if found != nil {
		return found, nil
	}
	return nil, fmt.Errorf("issue %s não encontrada no board %d", issueKey, boardID)
}

// UpdateIssueRank moves one issue before or after another issue in Jira Agile.
func (c *Client) UpdateIssueRank(issueKey, beforeIssue, afterIssue string) error {
	body := map[string]interface{}{"issues": []string{issueKey}}
	if beforeIssue != "" {
		body["rankBeforeIssue"] = beforeIssue
	}
	if afterIssue != "" {
		body["rankAfterIssue"] = afterIssue
	}
	status, err := c.doJSONStatus(http.MethodPut, c.agilePath("/issue/rank"), nil, body, nil)
	if err != nil {
		return err
	}
	if status == http.StatusMultiStatus {
		return fmt.Errorf("jira rank operation returned HTTP %d: partial failure", status)
	}
	return nil
}

// --- Agile (boards & sprints) ---
//
// Boards and sprints live under a separate REST API family
// (/rest/agile/1.0/...) that exists on both Cloud and Server/Data Center
// installs that have Jira Software enabled — it is not part of the core
// /rest/api/{2,3} family used above.

type Board struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"` // "scrum" or "kanban"
	Location struct {
		ProjectKey string `json:"projectKey"`
		Name       string `json:"name"`
	} `json:"location"`
}

type boardsResponse struct {
	Values     []Board `json:"values"`
	IsLast     bool    `json:"isLast"`
	StartAt    int     `json:"startAt"`
	MaxResults int     `json:"maxResults"`
}

type Sprint struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	State         string `json:"state"` // "active", "closed", "future"
	StartDate     string `json:"startDate,omitempty"`
	EndDate       string `json:"endDate,omitempty"`
	CompleteDate  string `json:"completeDate,omitempty"`
	OriginBoardID int    `json:"originBoardId,omitempty"`
	Goal          string `json:"goal,omitempty"`
}

type sprintsResponse struct {
	Values     []Sprint `json:"values"`
	IsLast     bool     `json:"isLast"`
	StartAt    int      `json:"startAt"`
	MaxResults int      `json:"maxResults"`
}

func (c *Client) agilePath(suffix string) string {
	return "/rest/agile/1.0" + suffix
}

// ListBoards returns boards visible to the user, optionally filtered by
// project key. It follows Jira's startAt pagination until the requested limit
// is reached or the server marks the response as the last page.
func (c *Client) ListBoards(projectKey string, maxResults int) ([]Board, error) {
	if maxResults <= 0 {
		maxResults = 50
	}
	boards := make([]Board, 0, maxResults)
	startAt := 0
	for len(boards) < maxResults {
		pageSize := maxResults - len(boards)
		if pageSize > 50 {
			pageSize = 50
		}
		q := url.Values{}
		q.Set("maxResults", strconv.Itoa(pageSize))
		q.Set("startAt", strconv.Itoa(startAt))
		if projectKey != "" {
			q.Set("projectKeyOrId", projectKey)
		}
		var out boardsResponse
		if err := c.doJSON(http.MethodGet, c.agilePath("/board"), q, nil, &out); err != nil {
			return nil, err
		}
		boards = append(boards, out.Values...)
		if out.IsLast || len(out.Values) == 0 {
			break
		}
		startAt += len(out.Values)
	}
	if len(boards) > maxResults {
		boards = boards[:maxResults]
	}
	return boards, nil
}

// GetBoard fetches a single board's details by ID.
func (c *Client) GetBoard(boardID int) (*Board, error) {
	var out Board
	if err := c.doJSON(http.MethodGet, c.agilePath("/board/"+strconv.Itoa(boardID)), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListSprints returns the sprints for a Scrum board, optionally filtered by
// state ("active", "closed", "future" — comma-separated to combine).
func (c *Client) ListSprints(boardID int, state string, maxResults int) ([]Sprint, error) {
	if maxResults <= 0 {
		maxResults = 50
	}
	q := url.Values{}
	q.Set("maxResults", strconv.Itoa(maxResults))
	if state != "" {
		q.Set("state", state)
	}
	var out sprintsResponse
	if err := c.doJSON(http.MethodGet, c.agilePath("/board/"+strconv.Itoa(boardID)+"/sprint"), q, nil, &out); err != nil {
		return nil, err
	}
	return out.Values, nil
}

// BoardIssues returns the issues on a board (backlog + active sprint items
// for Scrum boards, or the column contents for Kanban boards), optionally
// narrowed with an extra JQL filter.
func (c *Client) BoardIssues(boardID int, jql string, maxResults int, fields []string, startAt int) (*SearchResult, error) {
	if maxResults <= 0 {
		maxResults = 50
	}
	if startAt < 0 {
		return nil, fmt.Errorf("start_at deve ser não negativo")
	}
	q := url.Values{}
	q.Set("startAt", strconv.Itoa(startAt))
	q.Set("maxResults", strconv.Itoa(maxResults))
	if jql != "" {
		q.Set("jql", jql)
	}
	if len(fields) > 0 {
		q.Set("fields", strings.Join(fields, ","))
	}
	var out SearchResult
	if err := c.doJSON(http.MethodGet, c.agilePath("/board/"+strconv.Itoa(boardID)+"/issue"), q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SprintIssues returns the issues in a given sprint.
func (c *Client) SprintIssues(sprintID int, jql string, maxResults int, fields []string, startAt int) (*SearchResult, error) {
	if maxResults <= 0 {
		maxResults = 50
	}
	if startAt < 0 {
		return nil, fmt.Errorf("start_at deve ser não negativo")
	}
	q := url.Values{}
	q.Set("startAt", strconv.Itoa(startAt))
	q.Set("maxResults", strconv.Itoa(maxResults))
	if jql != "" {
		q.Set("jql", jql)
	}
	if len(fields) > 0 {
		q.Set("fields", strings.Join(fields, ","))
	}
	var out SearchResult
	if err := c.doJSON(http.MethodGet, c.agilePath("/sprint/"+strconv.Itoa(sprintID)+"/issue"), q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Attachments ---

// Attachment mirrors the metadata Jira embeds in issue.fields.attachment.
type Attachment struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType"`
	Content  string `json:"content"` // download URL
	Created  string `json:"created"`
	Author   struct {
		DisplayName string `json:"displayName"`
	} `json:"author"`
}

// ListAttachments returns attachment metadata for an issue. Jira exposes
// attachments as part of the issue's fields rather than a dedicated list
// endpoint, so this fetches the issue with just that field.
func (c *Client) ListAttachments(issueKey string) ([]Attachment, error) {
	issue, err := c.GetIssue(issueKey, []string{"attachment"}, nil)
	if err != nil {
		return nil, err
	}
	raw, ok := issue.Fields["attachment"]
	if !ok || raw == nil {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("re-encoding attachment metadata: %w", err)
	}
	var out []Attachment
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("decoding attachment metadata: %w", err)
	}
	return out, nil
}

// DownloadAttachment fetches a resolved attachment with a hard limit on bytes read.
func (c *Client) DownloadAttachment(attachment Attachment, limit int64) ([]byte, string, error) {
	base, err := url.Parse(c.cfg.BaseURL)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, "", fmt.Errorf("invalid Jira base URL")
	}
	rawURL := attachment.Content
	if c.cfg.Deployment == DeploymentCloud {
		// Use the configured API origin (the OAuth gateway in remote mode),
		// not the site URL returned by Jira in the attachment metadata.
		rawURL = c.cfg.BaseURL + c.apiPath("/attachment/content/"+url.PathEscape(attachment.ID)) + "?redirect=false"
	}
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, rawURL, nil)
	if err != nil || !sameAttachmentOrigin(base, req.URL) {
		return nil, "", fmt.Errorf("invalid Jira attachment content URL")
	}
	if err := c.authenticate(req); err != nil {
		return nil, "", err
	}

	downloadClient := *c.http
	downloadClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !sameAttachmentOrigin(base, next.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := readWithRetry(&downloadClient, req, true)
	if err != nil {
		return nil, "", &downloadTransportError{cause: err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", &APIError{StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"), Body: "ao baixar o anexo"}
	}
	if resp.ContentLength > limit {
		return nil, "", ErrAttachmentTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", fmt.Errorf("lendo o anexo do Jira: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, "", ErrAttachmentTooLarge
	}
	return data, resp.Header.Get("Content-Type"), nil
}

var ErrAttachmentTooLarge = errors.New("anexo excede o limite de download")

// Keep the underlying network error available for audit classification, but
// never include the attachment URL in the message returned to the MCP client.
type downloadTransportError struct{ cause error }

func (e *downloadTransportError) Error() string { return "não foi possível baixar o anexo do Jira" }
func (e *downloadTransportError) Unwrap() error { return e.cause }

func sameAttachmentOrigin(base, target *url.URL) bool {
	return target.User == nil && target.Scheme == base.Scheme && strings.EqualFold(target.Host, base.Host)
}

// DownloadAttachmentURL fetches raw bytes from an absolute attachment
// content URL, e.g. the "content" field returned by ListAttachments.
func (c *Client) DownloadAttachmentURL(rawURL string) (data []byte, contentType string, err error) {
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("building download request: %w", err)
	}
	if err := c.authenticate(req); err != nil {
		return nil, "", err
	}
	return c.doDownload(req)
}

func (c *Client) doDownload(req *http.Request) ([]byte, string, error) {
	resp, err := readWithRetry(c.http, req, true)
	if err != nil {
		return nil, "", fmt.Errorf("calling jira: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("reading attachment: %w", err)
	}
	if resp.StatusCode >= 300 {
		return nil, "", &APIError{StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"), Body: string(data)}
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// encodeDescription returns plain text as-is for Server/DC (api/2, which
// still takes wiki-markup strings) or as a minimal Atlassian Document Format
// document for Cloud (api/3, which requires ADF for rich-text fields).
func (c *Client) encodeDescription(text string) interface{} {
	if c.cfg.Deployment == DeploymentServer {
		return text
	}
	paragraphs := strings.Split(text, "\n\n")
	content := make([]map[string]interface{}, 0, len(paragraphs))
	for _, p := range paragraphs {
		if p == "" {
			continue
		}
		content = append(content, map[string]interface{}{
			"type": "paragraph",
			"content": []map[string]interface{}{
				{"type": "text", "text": p},
			},
		})
	}
	if len(content) == 0 {
		content = append(content, map[string]interface{}{
			"type":    "paragraph",
			"content": []map[string]interface{}{},
		})
	}
	return map[string]interface{}{
		"type":    "doc",
		"version": 1,
		"content": content,
	}
}
