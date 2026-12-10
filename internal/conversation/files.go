package conversation

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Overview-Note/overview/internal/core"
)

// Text files uploaded with a message.
//
// A file is stored as <conversation dir>/<conversation id>.files/<file id>,
// where the file id is "<number>-<safe name>". The directory sits beside the
// conversation file; listing conversations ignores directories, so the two
// never collide. The conversation file only records the ids.

const (
	filesDirSuffix  = ".files"
	maxFileNameLen  = 100
	defaultFileName = "file.txt"
)

var fileIDPattern = regexp.MustCompile(`^[0-9]{3,6}-[^/\\\x00-\x1f]{1,120}$`)

// FileRef names a stored file. ID is the file name inside the files directory;
// Name is the name to show.
type FileRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Image is true for a picture; its type follows from the file name.
	Image bool `json:"image,omitempty"`
}

// NewFile is a file to be saved with a message: a text file (Content) or an
// image (Data, base64). After CleanFiles an image carries its decoded bytes in
// raw and Content is empty.
type NewFile struct {
	Name    string `json:"name"`
	Content string `json:"content,omitempty"`
	Data    string `json:"data,omitempty"`
	raw     []byte
}

// imageTypes maps the extensions of the supported picture formats to their
// MIME type. The extension of a stored image always matches its real format.
var imageTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
}

// ImageMIME returns the MIME type for a file name with a supported picture
// extension, or "" for anything else.
func ImageMIME(name string) string {
	return imageTypes[strings.ToLower(filepath.Ext(name))]
}

// imageExt is the extension written for a detected MIME type.
func imageExt(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	return ""
}

// CleanFiles checks uploaded files and returns them ready to store.
//
// A text file (Content) must be valid UTF-8 without NUL, not empty and at most
// MaxFileBytes; a leading byte order mark is dropped and line endings become
// "\n". A name with a picture extension is refused for text, so a stored image
// is always an image.
//
// An image (Data, base64) is decoded and recognised by its bytes, not by its
// name or the type the client claims: PNG, JPEG, GIF and WebP are accepted, at
// most MaxImageBytes each. Its stored name gets
// the extension of the real format.
//
// Names are reduced to a safe plain file name. Cleaning twice gives the same
// result as cleaning once.
func CleanFiles(in []NewFile) ([]NewFile, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MaxFilesPerMessage {
		return nil, core.Invalidf("a message can carry at most %d files", MaxFilesPerMessage)
	}
	out := make([]NewFile, 0, len(in))
	for _, f := range in {
		if f.raw != nil {
			// Already cleaned: the handler checks the upload first and the store
			// checks again, so cleaning must give the same result twice.
			out = append(out, f)
			continue
		}
		name := safeFileName(f.Name)
		if f.Data != "" {
			if f.Content != "" {
				return nil, core.Invalidf("file %q must be either text or an image", name)
			}
			raw, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				return nil, core.Invalidf("image %q is not valid base64", name)
			}
			if len(raw) > MaxImageBytes {
				return nil, core.Invalidf("image %q is larger than %d KB", name, MaxImageBytes>>10)
			}
			ext := imageExt(http.DetectContentType(raw))
			if ext == "" {
				return nil, core.Invalidf("%q is not a supported image (PNG, JPEG, GIF or WebP)", name)
			}
			if ImageMIME(name) != "" {
				name = strings.TrimSuffix(name, name[len(name)-len(filepath.Ext(name)):])
			}
			name = safeFileName(name)
			if name == defaultFileName {
				name = "image"
			}
			out = append(out, NewFile{Name: name + ext, raw: raw})
			continue
		}
		if ImageMIME(name) != "" {
			return nil, core.Invalidf("%q looks like an image; send it as an image", name)
		}
		c := strings.TrimPrefix(f.Content, "\uFEFF")
		switch {
		case len(c) > MaxFileBytes:
			return nil, core.Invalidf("file %q is larger than %d KB", name, MaxFileBytes>>10)
		case strings.ContainsRune(c, 0):
			return nil, core.Invalidf("file %q is not a text file", name)
		case !utf8.ValidString(c):
			return nil, core.Invalidf("file %q is not valid UTF-8 text", name)
		}
		c = strings.ReplaceAll(strings.ReplaceAll(c, "\r\n", "\n"), "\r", "\n")
		if strings.TrimSpace(c) == "" {
			return nil, core.Invalidf("file %q is empty", name)
		}
		out = append(out, NewFile{Name: name, Content: c})
	}
	return out, nil
}

// safeFileName keeps the last path element and only letters, digits, spaces
// and . _ - ( ). Anything else becomes "_". It is never empty, has no leading
// or trailing dots or spaces, and is at most maxFileNameLen bytes.
func safeFileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r), r == ' ', r == '.', r == '_', r == '-', r == '(', r == ')':
			b.WriteRune(r)
		case unicode.IsControl(r):
			// dropped
		default:
			b.WriteByte('_')
		}
	}
	n := strings.Trim(strings.Join(strings.Fields(b.String()), " "), ". ")
	for len(n) > maxFileNameLen {
		_, size := utf8.DecodeLastRuneInString(n)
		n = n[:len(n)-size]
	}
	if n == "" {
		return defaultFileName
	}
	return n
}

func (s *Store) filesDir(id string) string { return filepath.Join(s.dir, id+filesDirSuffix) }

// fileSeq reads the number a file id starts with.
func fileSeq(id string) int {
	i := strings.IndexByte(id, '-')
	if i < 0 {
		return 0
	}
	n, _ := strconv.Atoi(id[:i])
	return n
}

// fileName is the display name of a file id.
func fileName(id string) string { return id[strings.IndexByte(id, '-')+1:] }

// saveFiles writes the files of a new message and returns their references.
// The caller holds the lock. When a file cannot be written the ones already
// written are removed.
func (s *Store) saveFiles(c Conversation, files []NewFile) ([]FileRef, error) {
	if len(files) == 0 {
		return nil, nil
	}
	next := 1
	for _, m := range c.Messages {
		for _, f := range m.Files {
			if n := fileSeq(f.ID); n >= next {
				next = n + 1
			}
		}
	}
	dir := s.filesDir(c.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	refs := make([]FileRef, 0, len(files))
	for i, f := range files {
		id := fmt.Sprintf("%03d-%s", next+i, f.Name)
		data := f.raw
		if data == nil {
			data = []byte(f.Content)
		}
		if err := atomicWrite(filepath.Join(dir, id), data); err != nil {
			s.removeFiles(c.ID, refs)
			return nil, err
		}
		refs = append(refs, FileRef{ID: id, Name: f.Name, Image: ImageMIME(f.Name) != ""})
	}
	return refs, nil
}

func (s *Store) removeFiles(convID string, refs []FileRef) {
	for _, r := range refs {
		_ = os.Remove(filepath.Join(s.filesDir(convID), r.ID))
	}
}

// ReadFile returns the text of a file stored with a conversation.
func (s *Store) ReadFile(convID, fileID string) (string, error) {
	b, err := s.ReadFileBytes(convID, fileID)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ReadFileBytes returns the bytes of a file stored with a conversation. Both
// ids are validated, so no other path can be reached.
func (s *Store) ReadFileBytes(convID, fileID string) ([]byte, error) {
	if !ValidID(convID) {
		return nil, core.Invalidf("invalid conversation id")
	}
	if !fileIDPattern.MatchString(fileID) {
		return nil, core.Invalidf("invalid file id")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := os.ReadFile(filepath.Join(s.filesDir(convID), fileID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, core.ErrNotFound
		}
		return nil, err
	}
	return b, nil
}

// trashFiles moves a deleted conversation's files next to its trashed file.
func (s *Store) trashFiles(id, trash string) {
	src := s.filesDir(id)
	if _, err := os.Stat(src); err != nil {
		return
	}
	dst := filepath.Join(trash, id+filesDirSuffix)
	if _, err := os.Stat(dst); err == nil {
		dst = filepath.Join(trash, fmt.Sprintf("%s.%d%s", id, s.now().UnixNano(), filesDirSuffix))
	}
	_ = os.Rename(src, dst)
}

// parseFiles reads the files= marker attribute. Entries that do not decode to
// a valid file id are skipped.
func parseFiles(attr string) []FileRef {
	if attr == "" {
		return nil
	}
	var out []FileRef
	for _, part := range strings.Split(attr, ",") {
		id, err := url.PathUnescape(part)
		if err != nil || !fileIDPattern.MatchString(id) {
			continue
		}
		name := fileName(id)
		out = append(out, FileRef{ID: id, Name: name, Image: ImageMIME(name) != ""})
	}
	return out
}
