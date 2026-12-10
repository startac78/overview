package server

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/Overview-Note/overview/internal/ai"
	"github.com/Overview-Note/overview/internal/conversation"
)

// Pictures a user attached are handed to the model as images of the message
// that is waiting for an answer, not as text. Pictures of earlier turns are not
// sent again: a model that can see has already answered them, and sending them
// every turn would multiply the cost and the request size. The text of those
// earlier messages names the picture instead, so the model knows it existed.

// maxReplyImages bounds the pictures sent with one request. Up to three can
// arrive in one message, and messages that were never answered pile up in the
// same turn, so the most recent ones win.
const maxReplyImages = 6

// imageReader reads the bytes of a file stored with one conversation.
type imageReader func(fileID string) ([]byte, error)

// trailingUserStart is the index where the final run of user messages begins,
// the messages the model has not answered yet. It is len(msgs) when the last
// message is not from the user.
func trailingUserStart(msgs []conversation.Message) int {
	i := len(msgs)
	for i > 0 && msgs[i-1].Role == conversation.RoleUser {
		i--
	}
	return i
}

// imageNotes lists the pictures of a message as text lines for the model.
func imageNotes(m conversation.Message, pending bool) string {
	var b strings.Builder
	for _, f := range m.Files {
		if !f.Image {
			continue
		}
		if pending {
			fmt.Fprintf(&b, "\n\n[Attached image: %s]", f.Name)
		} else {
			fmt.Fprintf(&b, "\n\n[Image attached earlier, not shown again: %s]", f.Name)
		}
	}
	return b.String()
}

// replyImages loads the pictures of the unanswered user messages. A picture
// that cannot be read or is not a picture is reported by name instead of
// failing the request, so the user can still retry.
func replyImages(msgs []conversation.Message, read imageReader) (images []ai.Image, unavailable []string) {
	var refs []conversation.FileRef
	for _, m := range msgs[trailingUserStart(msgs):] {
		for _, f := range m.Files {
			if f.Image {
				refs = append(refs, f)
			}
		}
	}
	if len(refs) > maxReplyImages {
		refs = refs[len(refs)-maxReplyImages:]
	}
	for _, f := range refs {
		var data []byte
		var err error
		if read != nil {
			data, err = read(f.ID)
		}
		mime := http.DetectContentType(data)
		if err != nil || len(data) == 0 || !strings.HasPrefix(mime, "image/") || conversation.ImageMIME(f.Name) == "" {
			unavailable = append(unavailable, f.Name)
			continue
		}
		images = append(images, ai.Image{MIME: mime, Data: data})
	}
	return images, unavailable
}

// withImages attaches the pictures to the last message when it is from the
// user, and names the ones that could not be read. The slice is not modified
// in place.
func withImages(history []ai.Message, images []ai.Image, unavailable []string) []ai.Message {
	n := len(history)
	if (len(images) == 0 && len(unavailable) == 0) || n == 0 || history[n-1].Role != conversation.RoleUser {
		return history
	}
	out := make([]ai.Message, n)
	copy(out, history)
	out[n-1].Images = images
	for _, name := range unavailable {
		out[n-1].Content += fmt.Sprintf("\n\n(image unavailable: %s)", name)
	}
	return out
}

// imageRejected is the message shown when a provider refused a request that
// carried pictures. It cannot tell a model that lacks vision from other
// client errors, so it says what to try and passes the provider's words on.
func imageRejected(model string, err error) string {
	detail := err.Error()
	if se, ok := asStatusError(err); ok {
		detail = fmt.Sprintf("%d %s", se.Status, se.Body)
	}
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "…"
	}
	return fmt.Sprintf("Model %q refused the request that contains an image. It may not support images. "+
		"Choose a vision-capable model and press Retry. Provider said: %s", model, detail)
}
