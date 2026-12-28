package jira

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

const svgNamespace = "http://www.w3.org/2000/svg"

// Accept a static SVG subset. Do not pass through CSS, references, embedded
// documents, animations or unknown elements that a browser could interpret.
func staticSVGElement(el xml.StartElement) bool {
	if el.Name.Space != "" && el.Name.Space != svgNamespace {
		return false
	}
	switch el.Name.Local {
	case "svg", "g", "title", "desc", "path", "circle", "ellipse", "line", "polyline", "polygon", "rect", "text", "tspan":
	default:
		return false
	}
	for _, attr := range el.Attr {
		if attr.Name.Space != "" {
			return false
		}
		switch attr.Name.Local {
		case "xmlns":
			if attr.Value != svgNamespace {
				return false
			}
		case "fill", "stroke", "color":
			// Plain names and hex colors only; no CSS functions or escapes.
			for _, r := range attr.Value {
				allowed := r == '#' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
				if !allowed {
					return false
				}
			}
		case "id", "version", "viewBox", "preserveAspectRatio", "width", "height",
			"x", "y", "dx", "dy", "x1", "x2", "y1", "y2", "cx", "cy", "r", "rx", "ry",
			"d", "points", "transform", "opacity", "fill-opacity", "fill-rule", "stroke-opacity",
			"stroke-width", "stroke-linecap", "stroke-linejoin", "stroke-dasharray", "font-size", "text-anchor":
		default:
			return false
		}
	}
	return true
}

func staticXML(data []byte, svg bool) bool {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	seen := false
	for {
		token, err := d.Token()
		if err == io.EOF {
			return seen && depth == 0
		}
		if err != nil {
			return false
		}
		switch v := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if seen || svg && v.Name.Local != "svg" {
					return false
				}
				seen = true
			}
			depth++
			if depth > 128 {
				return false
			}
			if svg {
				if !staticSVGElement(v) {
					return false
				}
			} else if v.Name.Space == svgNamespace || strings.EqualFold(v.Name.Local, "svg") || strings.EqualFold(v.Name.Local, "script") {
				return false
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(v)) != 0 {
				return false
			}
		case xml.ProcInst:
			if seen || v.Target != "xml" {
				return false
			}
		case xml.Directive:
			return false
		}
	}
}
