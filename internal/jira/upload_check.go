package jira

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Sniff only for validation. Never promote a detected type to an allowed one.
func matchesUpload(ext string, data []byte) bool {
	has := func(s string) bool { return bytes.HasPrefix(data, []byte(s)) }
	text := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if has("MZ") || has("\x7fELF") || has("\x00asm") || has("\xca\xfe\xba\xbe") ||
		has("\xce\xfa\xed\xfe") || has("\xcf\xfa\xed\xfe") || has("\xfe\xed\xfa\xce") || has("\xfe\xed\xfa\xcf") ||
		bytes.HasPrefix(bytes.TrimSpace(text), []byte("#!")) ||
		(len(data) >= 512 && string(data[len(data)-512:len(data)-508]) == "koly") {
		return false
	}
	detected, _, _ := strings.Cut(http.DetectContentType(data), ";")
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "bmp", "pdf":
		return detected == UploadContentType(ext)
	case "ogg":
		return detected == "application/ogg"
	case "wav":
		return detected == "audio/wave"
	case "avi":
		return detected == "video/avi"
	case "gz", "tgz":
		return detected == "application/x-gzip"
	case "mp4", "mov", "m4v", "heic", "heif", "avif", "m4a":
		return matchesBrand(ext, data)
	case "webm", "mkv":
		docType := "\x42\x82\x84webm"
		if ext == "mkv" {
			docType = "\x42\x82\x88matroska"
		}
		return has("\x1a\x45\xdf\xa3") && bytes.Contains(data[:min(len(data), 512)], []byte(docType))
	case "tif", "tiff":
		return has("II*\x00") || has("MM\x00*")
	case "mp3":
		return detected == "audio/mpeg" || len(data) >= 4 && data[0] == 0xff && data[1]&0xe6 == 0xe2
	case "flac":
		return has("fLaC")
	case "mpeg":
		return has("\x00\x00\x01\xba") || has("\x00\x00\x01\xb3")
	case "zip", "docx", "xlsx", "pptx", "odt", "ods":
		return matchesZip(ext, data)
	case "tar":
		return len(data) >= 512 && string(data[257:262]) == "ustar"
	case "7z":
		return has("7z\xbc\xaf\x27\x1c")
	case "rar":
		return has("Rar!\x1a\x07\x00") || has("Rar!\x1a\x07\x01\x00")
	case "bz2":
		return has("BZh")
	case "xz":
		return has("\xfd7zXZ\x00")
	case "zst":
		return has("\x28\xb5\x2f\xfd")
	case "pcap":
		return has("\xd4\xc3\xb2\xa1") || has("\xa1\xb2\xc3\xd4") || has("\x4d\x3c\xb2\xa1") || has("\xa1\xb2\x3c\x4d")
	case "pcapng":
		return has("\x0a\x0d\x0d\x0a")
	case "rtf":
		return has(`{\rtf`)
	case "svg", "xml":
		return staticXML(text, ext == "svg")
	case "json", "har":
		return utf8.Valid(text) && json.Valid(text)
	case "jsonl", "ndjson":
		for line := range bytes.Lines(text) {
			if !json.Valid(line) {
				return false
			}
		}
		return len(text) > 0 && utf8.Valid(text)
	case "txt", "log", "md", "csv", "tsv", "yaml", "yml", "diff", "patch", "trace", "text":
		start := bytes.TrimSpace(text)
		if len(start) > 0 && start[0] == '<' {
			tag := strings.ToLower(string(start[:min(len(start), 16)]))
			if strings.HasPrefix(tag, "<svg") || strings.HasPrefix(tag, "<script") || strings.HasPrefix(tag, "<?php") {
				return false
			}
		}
		return detected == "text/plain" && utf8.Valid(text) && !bytes.ContainsRune(text, 0)
	default:
		return false
	}
}

func matchesBrand(ext string, data []byte) bool {
	if len(data) < 16 || string(data[4:8]) != "ftyp" {
		return false
	}
	size := binary.BigEndian.Uint32(data)
	if size < 16 || size%4 != 0 || uint64(size) > uint64(len(data)) {
		return false
	}
	switch string(data[8:12]) {
	case "qt  ":
		return ext == "mov"
	case "avif", "avis":
		return ext == "avif"
	case "heic", "heix", "hevc", "hevx", "mif1", "msf1":
		return ext == "heic" || ext == "heif"
	case "M4A ", "M4B ":
		return ext == "m4a"
	case "isom", "iso2", "iso3", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "M4V ", "dash", "MSNV":
		return ext == "mp4" || ext == "m4v"
	}
	return false
}

func matchesZip(ext string, data []byte) bool {
	if !bytes.HasPrefix(data, []byte("PK\x03\x04")) && !bytes.HasPrefix(data, []byte("PK\x05\x06")) {
		return false
	}
	if ext == "zip" {
		return true
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return false
	}
	if ext == "odt" || ext == "ods" {
		// ODF requires the uncompressed mimetype entry first.
		if len(z.File) == 0 || z.File[0].Name != "mimetype" || z.File[0].Method != zip.Store {
			return false
		}
		r, err := z.File[0].Open()
		if err != nil {
			return false
		}
		defer func() { _ = r.Close() }()
		value, err := io.ReadAll(io.LimitReader(r, 128))
		return err == nil && string(value) == UploadContentType(ext)
	}
	main := map[string]string{"docx": "word/document.xml", "xlsx": "xl/workbook.xml", "pptx": "ppt/presentation.xml"}[ext]
	var found, types bool
	for _, file := range z.File {
		if strings.HasSuffix(strings.ToLower(file.Name), "/vbaproject.bin") {
			return false
		}
		found = found || file.Name == main
		types = types || file.Name == "[Content_Types].xml"
	}
	return found && types
}
