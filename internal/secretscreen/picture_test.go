package secretscreen

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
)

// TestAPictureFieldIsKeptByteForByteOrRefused: a shape's picture field
// passes a PNG in base64 untouched, which the text rule would blank, and
// refuses the reply when it holds anything else; the other fields are
// screened as before.
func TestAPictureFieldIsKeptByteForByteOrRefused(t *testing.T) {
	shape := Shape{Fields: []string{"sha256", "note", "data"}, Picture: "data"}
	img := image.NewGray(image.Rect(0, 0, 16, 16))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 37)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	picture := b.Bytes()
	encoded := base64.StdEncoding.EncodeToString(picture)
	if Text(encoded) == encoded {
		t.Fatal("the text rule leaves the picture alone; the case needs one it would blank")
	}
	out, err := Reply(shape, nil, json.RawMessage(`{"sha256":"abc","note":"token ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","data":"`+encoded+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		SHA256, Note string
		Data         []byte
	}
	if err := json.Unmarshal(out, &got); err != nil || !bytes.Equal(got.Data, picture) || got.SHA256 != "abc" || strings.Contains(got.Note, "ghp_") {
		t.Fatalf("Reply = %s, %v; want the PNG whole and the note screened", out, err)
	}
	for name, value := range map[string]string{
		"text":           `"ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`,
		"text in base64": `"` + base64.StdEncoding.EncodeToString([]byte("token=ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")) + `"`,
		"not a PNG":      `"` + base64.StdEncoding.EncodeToString(append([]byte("\x89PNG\r\n\x1a\n"), picture[16:]...)) + `"`,
		"an object":      `{"text":"x"}`,
		"unpadded":       `"` + base64.RawStdEncoding.EncodeToString(picture) + `"`,
	} {
		if out, err := Reply(shape, nil, json.RawMessage(`{"sha256":"abc","data":`+value+`}`)); err == nil {
			t.Errorf("a picture field holding %s = %s; want the reply refused", name, out)
		}
	}
}

// TestAPictureFieldNeedsItsFieldListed: Check refuses a shape whose picture
// field its fields do not list, and Reply keeps no picture it does not.
func TestAPictureFieldNeedsItsFieldListed(t *testing.T) {
	unlisted := Shape{Fields: []string{"sha256"}, Picture: "data"}
	if err := Check(unlisted); err == nil {
		t.Fatal("Check passed a picture field its fields do not list")
	}
	if err := Check(Shape{Fields: []string{"sha256", "data"}, Picture: "data"}); err != nil {
		t.Fatalf("Check of a listed picture field: %v", err)
	}
	img := image.NewGray(image.Rect(0, 0, 2, 2))
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	out, err := Reply(unlisted, nil, json.RawMessage(`{"sha256":"abc","data":"`+base64.StdEncoding.EncodeToString(b.Bytes())+`"}`))
	if err != nil || strings.Contains(string(out), "data") {
		t.Fatalf("Reply with an unlisted picture field = %s, %v; want no picture", out, err)
	}
}
