package jira

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestUploadSignatures(t *testing.T) {
	brand := func(s string) string { return "\x00\x00\x00\x10ftyp" + s + "\x00\x00\x00\x00" }
	samples := map[string]string{
		"png": "\x89PNG\r\n\x1a\n", "jpg": "\xff\xd8\xff", "jpeg": "\xff\xd8\xff", "gif": "GIF89a",
		"webp": "RIFF1234WEBPVP8 ", "heic": brand("heic"), "heif": brand("mif1"), "avif": brand("avif"),
		"bmp": "BM", "tif": "II*\x00", "tiff": "MM\x00*", "pdf": "%PDF-1.7",
		"mp4": brand("isom"), "m4v": brand("M4V "), "mov": brand("qt  "), "m4a": brand("M4A "),
		"webm": "\x1a\x45\xdf\xa3\x87\x42\x82\x84webm", "mkv": "\x1a\x45\xdf\xa3\x8b\x42\x82\x88matroska",
		"mpeg": "\x00\x00\x01\xba", "avi": "RIFF1234AVI ", "flac": "fLaC", "mp3": "ID3",
		"ogg": "OggS\x00", "wav": "RIFF1234WAVE",
		"svg": `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><g><path fill="#222" d="M0 0"/></g></svg>`,
		"xml": `<data><value/></data>`, "har": `{"log":{}}`, "json": "[]", "jsonl": "{}\n{}\n", "ndjson": "{}\n",
		"zip": "PK\x03\x04", "gz": "\x1f\x8b\x08", "tgz": "\x1f\x8b\x08",
		"tar": strings.Repeat("\x00", 257) + "ustar" + strings.Repeat("\x00", 250),
		"rar": "Rar!\x1a\x07\x00", "7z": "7z\xbc\xaf\x27\x1c", "bz2": "BZh", "xz": "\xfd7zXZ\x00", "zst": "\x28\xb5\x2f\xfd",
		"rtf": `{\rtf1}`, "pcap": "\xd4\xc3\xb2\xa1", "pcapng": "\x0a\x0d\x0d\x0a",
	}
	for _, ext := range strings.Fields("txt log md csv tsv yaml yml diff patch trace text") {
		samples[ext] = "Olá\n"
	}
	for ext, main := range map[string]string{"docx": "word/document.xml", "xlsx": "xl/workbook.xml", "pptx": "ppt/presentation.xml", "odt": "mimetype", "ods": "mimetype"} {
		samples[ext] = officeSample(t, main, ext)
		if matchesUpload(ext, []byte("PK\x03\x04")) || matchesUpload(ext, []byte("PK\x03\x04broken")) {
			t.Errorf("malformed ZIP accepted as %s", ext)
		}
	}
	for ext := range uploadTypes {
		sample, ok := samples[ext]
		if !ok || !matchesUpload(ext, []byte(sample)) {
			t.Errorf("missing or rejected signature for %s", ext)
		}
		for _, forbidden := range []string{"MZ", "\x7fELF", "\xcf\xfa\xed\xfe", "\x00asm", "\xca\xfe\xba\xbe", "\xef\xbb\xbf #!/bin/sh\n"} {
			if matchesUpload(ext, []byte(forbidden+sample)) {
				t.Errorf("executable accepted as %s", ext)
			}
		}
	}
	for ext, invalid := range map[string]string{
		"mp4": brand("avif"), "webm": samples["mkv"], "xlsx": samples["docx"], "odt": samples["ods"],
		"har": "{", "log": "\x00", "jsonl": "{}\ninvalid", "txt": "<svg onload='x'/>", "jpg": samples["png"],
	} {
		if matchesUpload(ext, []byte(invalid)) {
			t.Errorf("accepted mismatched content for %s", ext)
		}
	}
}

func officeSample(t *testing.T, main, ext string) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range []string{main, "[Content_Types].xml"} {
		part, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(UploadContentType(ext))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestUploadRejectsActiveSVG(t *testing.T) {
	for _, sample := range []string{
		`<svg onload="x"/>`, `<svg><script/></svg>`, `<svg><foreignObject/></svg>`,
		`<svg><image href="https://example.org"/></svg>`, `<svg><use href="#x"/></svg>`,
		`<svg><animate/></svg>`, `<svg><style/></svg>`, `<svg style="fill:red"/>`,
		`<svg fill="u&#114;l(https://example.org)"/>`, `<svg xmlns="other"/>`,
		`<?xml-stylesheet href="x"?><svg/>`, `<!DOCTYPE svg><svg/>`, `<svg/><svg/>`, `<svg>`, `<html/>`,
	} {
		if matchesUpload("svg", []byte(sample)) {
			t.Errorf("accepted %q", sample)
		}
	}
}
