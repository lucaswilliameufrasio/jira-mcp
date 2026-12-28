package jira

import (
	"path/filepath"
	"strings"
)

func UploadExtension(name string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
}

// Only reviewed data formats may be enabled. Host MIME databases also
// contain executables and vary between desktop and container installations.
var uploadTypes = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg",
	"gif": "image/gif", "webp": "image/webp", "heic": "image/heic", "svg": "image/svg+xml",
	"mp4": "video/mp4", "mov": "video/quicktime", "webm": "video/webm", "m4v": "video/x-m4v",
	"pdf":  "application/pdf",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"odt":  "application/vnd.oasis.opendocument.text", "ods": "application/vnd.oasis.opendocument.spreadsheet",
	"txt": "text/plain", "log": "text/plain", "md": "text/markdown",
	"csv": "text/csv", "tsv": "text/tab-separated-values", "json": "application/json",
	"xml": "application/xml", "yaml": "application/yaml", "yml": "application/yaml", "har": "application/json",
	"zip": "application/zip", "gz": "application/gzip", "tar": "application/x-tar",

	// Optional formats.
	"bmp": "image/bmp", "avif": "image/avif", "heif": "image/heif", "tif": "image/tiff", "tiff": "image/tiff",
	"mp3": "audio/mpeg", "wav": "audio/wav", "ogg": "audio/ogg", "m4a": "audio/mp4", "flac": "audio/flac",
	"avi": "video/x-msvideo", "mkv": "video/x-matroska", "mpeg": "video/mpeg",
	"7z": "application/x-7z-compressed", "rar": "application/vnd.rar", "tgz": "application/gzip",
	"bz2": "application/x-bzip2", "xz": "application/x-xz", "zst": "application/zstd",
	"jsonl": "application/jsonl", "ndjson": "application/x-ndjson", "rtf": "application/rtf",
	"diff": "text/x-diff", "patch": "text/x-diff", "trace": "text/plain", "text": "text/plain",
	"pcap": "application/vnd.tcpdump.pcap", "pcapng": "application/x-pcapng",
}

func UploadContentType(extension string) string {
	return uploadTypes[extension]
}
