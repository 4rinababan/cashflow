package receiptstore

import (
	"bytes"
	"errors"
	"testing"
)

func TestDetectImageType(t *testing.T) {
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, 'J', 'F', 'I', 'F', 0}
	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0}
	webp := append(append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), 0, 0, 0, 0), 0, 0)
	big := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0}, MaxImageBytes)...)

	cases := []struct {
		name string
		in   []byte
		want string
		err  error
	}{
		{"jpeg", jpeg, "image/jpeg", nil},
		{"png", png, "image/png", nil},
		{"webp", webp, "image/webp", nil},
		{"gif", []byte("GIF89a\x01\x00\x01\x00"), "", ErrInvalidImage},
		{"text", []byte("hello world"), "", ErrInvalidImage},
		{"empty", nil, "", ErrInvalidImage},
		{"too big", big, "", ErrInvalidImage},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := DetectImageType(c.in)
			if !errors.Is(err, c.err) || got != c.want {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, err, c.want, c.err)
			}
		})
	}
}
