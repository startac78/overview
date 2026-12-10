package conversation

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Overview-Note/overview/internal/core"
)

func testImage() image.Image {
	m := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := 0; x < 4; x++ {
		for y := 0; y < 4; y++ {
			m.Set(x, y, color.RGBA{R: uint8(60 * x), G: uint8(60 * y), B: 200, A: 255})
		}
	}
	return m
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, testImage()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, testImage(), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gifBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := gif.Encode(&b, testImage(), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// webpBytes is just enough of a RIFF/WEBP container for type detection.
func webpBytes() []byte {
	return append([]byte("RIFF\x1a\x00\x00\x00WEBPVP8 "), make([]byte, 20)...)
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func TestCleanFilesAcceptsImagesByContent(t *testing.T) {
	cases := []struct {
		name, given string
		data        []byte
		want        string
	}{
		{"png", "shot.png", pngBytes(t), "shot.png"},
		{"jpeg", "photo.jpeg", jpegBytes(t), "photo.jpg"},
		{"gif", "anim.gif", gifBytes(t), "anim.gif"},
		{"webp", "pic.webp", webpBytes(), "pic.webp"},
		{"name lies about format", "cat.png", jpegBytes(t), "cat.jpg"},
		{"upper case extension", "SHOT.PNG", pngBytes(t), "SHOT.png"},
		{"no extension", "Pasted image", pngBytes(t), "Pasted image.png"},
		{"no name at all", "", pngBytes(t), "image.png"},
		{"path in name", `C:\Users\x\..\secret.png`, pngBytes(t), "secret.png"},
	}
	for _, tc := range cases {
		out, err := CleanFiles([]NewFile{{Name: tc.given, Data: b64(tc.data)}})
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if len(out) != 1 || out[0].Name != tc.want || !bytes.Equal(out[0].raw, tc.data) || out[0].Content != "" {
			t.Errorf("%s: got %+v, want name %q", tc.name, out, tc.want)
		}
	}
}

func TestCleanFilesRejectsBadImages(t *testing.T) {
	big := make([]byte, MaxImageBytes+1)
	copy(big, pngBytes(t))
	for name, in := range map[string]NewFile{
		"not base64":         {Name: "a.png", Data: "!!!not base64!!!"},
		"lone padding":       {Name: "a.png", Data: "="},
		"text pretending":    {Name: "a.png", Data: b64([]byte("hello, this is text"))},
		"svg":                {Name: "a.svg", Data: b64([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))},
		"html":               {Name: "a.png", Data: b64([]byte("<html><script>alert(1)</script></html>"))},
		"pdf":                {Name: "a.png", Data: b64([]byte("%PDF-1.4 ..."))},
		"too large":          {Name: "a.png", Data: b64(big)},
		"text and image":     {Name: "a.png", Content: "x", Data: b64(pngBytes(t))},
		"png extension text": {Name: "notes.png", Content: "just text"},
		"jpg extension text": {Name: "Notes.JPG", Content: "just text"},
	} {
		if _, err := CleanFiles([]NewFile{in}); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	// A normal text file is still fine.
	if _, err := CleanFiles([]NewFile{{Name: "notes.txt", Content: "ok"}}); err != nil {
		t.Errorf("text file: %v", err)
	}
}

func TestImagesCountTowardTheFileLimit(t *testing.T) {
	img := NewFile{Name: "a.png", Data: b64(pngBytes(t))}
	if _, err := CleanFiles([]NewFile{img, img, img}); err != nil {
		t.Fatalf("three images: %v", err)
	}
	if _, err := CleanFiles([]NewFile{img, img, img, {Name: "t.txt", Content: "x"}}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("four files: err = %v, want ErrInvalid", err)
	}
}

func TestImageStoredReadBackAndMarked(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	data := pngBytes(t)
	conv, err := s.AppendUserWith(c.ID, "look", nil, []NewFile{
		{Name: "shot.png", Data: b64(data)},
		{Name: "notes.txt", Content: "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	files := conv.Messages[0].Files
	if len(files) != 2 || !files[0].Image || files[1].Image || files[0].ID != "001-shot.png" {
		t.Fatalf("files = %+v", files)
	}
	onDisk, err := os.ReadFile(filepath.Join(s.Dir(), c.ID+".files", files[0].ID))
	if err != nil || !bytes.Equal(onDisk, data) {
		t.Fatalf("image bytes on disk differ: %v", err)
	}
	if got, err := s.ReadFileBytes(c.ID, files[0].ID); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("ReadFileBytes: %v", err)
	}
	if txt, err := s.ReadFile(c.ID, files[1].ID); err != nil || txt != "hello" {
		t.Fatalf("ReadFile text: %q %v", txt, err)
	}

	md, _ := os.ReadFile(filepath.Join(s.Dir(), c.ID+".md"))
	if !strings.Contains(string(md), "files=001-shot.png,002-notes.txt") || strings.Contains(string(md), "iVBOR") {
		t.Fatalf("marker must list the ids and never hold image data:\n%s", md)
	}

	again, err := s.Get(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	g := again.Messages[0].Files
	if len(g) != 2 || !g[0].Image || g[1].Image || g[0].Name != "shot.png" {
		t.Fatalf("reloaded files = %+v", g)
	}
}

func TestReadFileBytesRejectsOtherPaths(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	for _, id := range []string{"../x", "001-../../etc/passwd", "", "1-a.png", "001-a/b.png"} {
		if _, err := s.ReadFileBytes(c.ID, id); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("id %q: err = %v, want ErrInvalid", id, err)
		}
	}
	if _, err := s.ReadFileBytes("../etc", "001-a.png"); !errors.Is(err, core.ErrInvalid) {
		t.Errorf("bad conversation id accepted: %v", err)
	}
	if _, err := s.ReadFileBytes(c.ID, "001-missing.png"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("missing file: err = %v, want ErrNotFound", err)
	}
}

func TestTookRoundTrip(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	if _, err := s.AppendUser(c.ID, "q", nil); err != nil {
		t.Fatal(err)
	}
	conv, err := s.AppendReply(c.ID, "a", "nim-fast", 8200*time.Millisecond+400*time.Microsecond)
	if err != nil {
		t.Fatal(err)
	}
	if m := conv.Messages[1]; m.TookMs != 8200 || m.Model != "nim-fast" {
		t.Fatalf("reply = %+v", m)
	}
	md, _ := os.ReadFile(filepath.Join(s.Dir(), c.ID+".md"))
	if !strings.Contains(string(md), "role=assistant at=") || !strings.Contains(string(md), " model=nim-fast took=8200 -->") {
		t.Fatalf("marker:\n%s", md)
	}
	got, _ := s.Get(c.ID)
	if got.Messages[1].TookMs != 8200 || got.Messages[0].TookMs != 0 {
		t.Fatalf("reloaded = %+v", got.Messages)
	}

	// No duration, or none worth recording: no attribute.
	for _, d := range []time.Duration{0, -time.Second} {
		conv, err = s.AppendReply(c.ID, "b", "m", d)
		if err != nil || conv.Messages[len(conv.Messages)-1].TookMs != 0 {
			t.Fatalf("d=%v: %+v %v", d, conv.Messages, err)
		}
	}
	// A very fast answer is recorded as at least 1 ms, not dropped.
	conv, _ = s.AppendReply(c.ID, "c", "m", 100*time.Microsecond)
	if conv.Messages[len(conv.Messages)-1].TookMs != 1 {
		t.Fatalf("sub-ms = %+v", conv.Messages[len(conv.Messages)-1])
	}
	md, _ = os.ReadFile(filepath.Join(s.Dir(), c.ID+".md"))
	if strings.Count(string(md), "took=") != 2 {
		t.Fatalf("expected two took attributes:\n%s", md)
	}
}

func TestTookMarkerParsing(t *testing.T) {
	const id = "01JABCDEFGHJKMNPQRSTVWXYZ0"
	doc := "---\nid: " + id + "\ntitle: \"t\"\ncreated: \"2026-12-10T00:00:00Z\"\nupdated: \"2026-12-10T00:00:00Z\"\ntype: conversation\nstatus: active\n---\n\n# Conversation\n" +
		"\n<!-- overview:message role=user at=2026-12-10T00:00:00Z files=001-a.png -->\n## User\n\nq\n" +
		"\n<!-- overview:message role=assistant at=2026-12-10T00:00:09Z model=m took=9000 -->\n## Assistant\n\nold-style and new\n" +
		"\n<!-- overview:message role=assistant at=2026-12-10T00:00:10Z model=m -->\n## Assistant\n\nno took\n"
	c, err := parse(id, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Messages) != 3 || c.Messages[1].TookMs != 9000 || c.Messages[2].TookMs != 0 || !c.Messages[0].Files[0].Image {
		t.Fatalf("messages = %+v", c.Messages)
	}
}

func TestOnlyAssistantMessagesKeepTook(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	conv, err := s.appendFull(c.ID, RoleUser, "q", "", nil, nil, 5*time.Second)
	if err != nil || conv.Messages[0].TookMs != 0 {
		t.Fatalf("user message kept took: %+v %v", conv.Messages, err)
	}
}

func TestCleanFilesIsIdempotent(t *testing.T) {
	once, err := CleanFiles([]NewFile{
		{Name: "../a b.PNG", Data: b64(pngBytes(t))},
		{Name: "n.txt", Content: "x\r\ny"},
	})
	if err != nil {
		t.Fatal(err)
	}
	twice, err := CleanFiles(once)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if len(twice) != 2 || twice[0].Name != once[0].Name || !bytes.Equal(twice[0].raw, once[0].raw) ||
		twice[1].Name != once[1].Name || twice[1].Content != once[1].Content {
		t.Fatalf("once %+v, twice %+v", once, twice)
	}
}
