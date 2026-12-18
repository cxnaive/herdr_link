package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxVideoPreviewBytes = 512 * 1024 * 1024

// DownloadFile is read-only. download_revision is never a file-write token.
// Metadata and chunks stay bounded even when the original file is very large.
type DownloadFile struct {
	Path             string `json:"path"`
	MediaType        string `json:"media_type"`
	Kind             string `json:"kind"`
	Size             int64  `json:"size"`
	ReadOnly         bool   `json:"read_only"`
	PreviewAvailable bool   `json:"preview_available"`
	PreviewReason    string `json:"preview_reason,omitempty"`
	DownloadRevision string `json:"download_revision"`
	MetadataOnly     bool   `json:"metadata_only"`
	Data             string `json:"data"`
	Offset           int64  `json:"offset"`
	NextCursor       string `json:"next_cursor"`
	ChunkSHA256      string `json:"chunk_sha256,omitempty"`
}

func downloadRevision(file *os.File, info os.FileInfo) string {
	// Include inode and change time where available, not access time (reads change it).
	identity := fmt.Sprintf("%d:%d:%d", info.Size(), info.ModTime().UnixNano(), info.Mode())
	identity += downloadRevisionPlatformIdentity(file, info)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

func ReadDownloadChunk(workspace, path, cursor, expected string, metadata bool) (DownloadFile, error) {
	target, err := openReadTarget(workspace, path, false)
	if err != nil {
		return DownloadFile{}, err
	}
	defer target.Close()
	file, info, err := target.root.regularFile(target.relPath)
	if err != nil {
		return DownloadFile{}, err
	}
	defer file.Close()
	revision := downloadRevision(file, info)
	offset := int64(0)
	if metadata {
		if cursor != "" || expected != "" {
			return DownloadFile{}, publicError("Invalid file metadata request")
		}
	} else {
		if len(expected) != 64 || expected != revision {
			return DownloadFile{}, publicError("File changed; reopen it before downloading")
		}
		if cursor != "" {
			offset, err = strconv.ParseInt(cursor, 10, 64)
			if err != nil || offset <= 0 || cursor != strconv.FormatInt(offset, 10) {
				return DownloadFile{}, publicError("Invalid download cursor")
			}
		}
		if offset > info.Size() {
			return DownloadFile{}, publicError("Download cursor exceeds file size")
		}
	}
	sample := make([]byte, min(int64(512), info.Size()))
	if _, err := file.ReadAt(sample, 0); err != nil {
		return DownloadFile{}, publicError("File metadata could not be read")
	}
	media := strings.Split(http.DetectContentType(sample), ";")[0]
	kind := "binary"
	textSample := sample
	if info.Size() > int64(len(sample)) {
		// A UTF-8 code point can straddle the bounded sniff buffer.
		for trim := 0; trim < 3 && len(textSample) > 0 && !utf8.Valid(textSample); trim++ {
			textSample = textSample[:len(textSample)-1]
		}
	}
	switch {
	case bytes.HasPrefix(sample, []byte("%PDF-")):
		kind = "pdf"
		media = "application/pdf"
	case strings.HasPrefix(media, "image/") && media != "image/svg+xml":
		kind = "image"
	default:
		if videoMedia := detectVideoMediaType(sample, target.relPath, media); videoMedia != "" {
			kind = "video"
			media = videoMedia
		} else if utf8.Valid(textSample) && !bytes.ContainsRune(sample, 0) {
			kind = "text"
			media = "text/plain"
		}
	}
	preview := false
	switch kind {
	case "video":
		preview = info.Size() > 0 && info.Size() <= MaxVideoPreviewBytes
	case "text":
		preview = info.Size() <= maxTextBytes
	case "pdf", "image":
		preview = info.Size() <= MaxDocumentBytes
	}
	reason := ""
	if !preview {
		reason = "此文件不支持内置预览；仍可下载或分享原文件"
		if kind == "video" && info.Size() > MaxVideoPreviewBytes {
			reason = "视频超过 512 MiB 在线预览限制；仍可下载或分享原文件"
		} else if kind != "video" && info.Size() > MaxDocumentBytes {
			reason = "文件超过 12 MiB 预览限制；仍可下载或分享原文件"
		} else if kind == "text" && info.Size() > maxTextBytes {
			reason = "文本超过 1 MiB 预览限制；仍可下载或分享原文件"
		}
	}
	result := DownloadFile{Path: target.responsePath, MediaType: media, Kind: kind, Size: info.Size(), ReadOnly: true, PreviewAvailable: preview, PreviewReason: reason, DownloadRevision: revision, MetadataOnly: metadata, Offset: offset}
	if !metadata {
		data := make([]byte, min(int64(DocumentChunkBytes), info.Size()-offset))
		n, err := file.ReadAt(data, offset)
		if (err != nil && err != io.EOF) || n != len(data) {
			return DownloadFile{}, publicError("File changed or could not be read; retry download")
		}
		result.Data = base64.StdEncoding.EncodeToString(data)
		result.ChunkSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
		if end := offset + int64(len(data)); end < info.Size() {
			result.NextCursor = strconv.FormatInt(end, 10)
		}
	}
	after, err := file.Stat()
	if err != nil || downloadRevision(file, after) != revision {
		return DownloadFile{}, publicError("File changed during download; reopen it")
	}
	return result, nil
}

func detectVideoMediaType(sample []byte, relPath, detected string) string {
	ext := strings.ToLower(filepath.Ext(relPath))
	switch ext {
	case ".m4a", ".m4b", ".m4p", ".m4r", ".aac", ".heic", ".heif", ".avif":
		return ""
	}
	if len(sample) >= 12 && bytes.Equal(sample[4:8], []byte("ftyp")) {
		boxSize := int(binary.BigEndian.Uint32(sample[0:4]))
		if boxSize == 0 || (boxSize >= 12 && boxSize <= 64*1024) {
			major := string(sample[8:12])
			switch major {
			case "heic", "heix", "hevc", "hevx", "heim", "heis", "hevm", "hevs",
				"avif", "avis", "mif1", "msf1",
				"M4A ", "M4B ", "M4P ", "M4R ":
				return ""
			case "qt  ":
				return "video/quicktime"
			case "isom", "iso2", "iso3", "iso4", "iso5", "iso6",
				"mp41", "mp42", "avc1", "M4V ", "M4VH", "M4VP",
				"dash", "msnv", "mp71", "f4v ",
				"3gp4", "3gp5", "3gp6", "3gp7", "3g2a":
				return "video/mp4"
			}
			limit := len(sample)
			if boxSize > 0 && boxSize < limit {
				limit = boxSize
			}
			for i := 16; i+4 <= limit; i += 4 {
				brand := string(sample[i : i+4])
				if (ext == ".mp4" || ext == ".m4v") && (brand == "mp41" || brand == "mp42" || brand == "isom" || brand == "avc1") {
					return "video/mp4"
				}
				if ext == ".mov" && brand == "qt  " {
					return "video/quicktime"
				}
			}
		}
	}
	if len(sample) >= 4 && bytes.Equal(sample[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		if bytes.Contains(bytes.ToLower(sample), []byte("webm")) {
			return "video/webm"
		}
	}
	if detected == "video/mp4" || detected == "video/webm" {
		return detected
	}
	return ""
}
