package acpmock

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
)

// palette sends the same pixels by sandbox path and by ACP image block.
func (a *Agent) palette(ctx context.Context) error {
	img := image.NewRGBA(image.Rect(0, 0, 600, 100))
	for i, c := range []color.RGBA{{54, 56, 98, 255}, {108, 91, 155, 255}, {186, 111, 156, 255}, {241, 144, 140, 255}, {255, 202, 146, 255}} {
		draw.Draw(img, image.Rect(i*120, 0, (i+1)*120, 100), image.NewUniform(c), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	f, err := os.CreateTemp("/tmp", "dusk-*.png")
	if err != nil {
		return err
	}
	_, err = f.Write(buf.Bytes())
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	a.text(ctx, "**Dusk** · Five colors, from indigo to apricot.\n\n![Dusk palette](sandbox:"+f.Name()+")\n\n")
	a.text(ctx, "Each swatch is $600 \\div 5 = 120$ pixels wide.\n\n```mermaid\nflowchart LR\n  A[Palette] --> B[Export] --> C[PNG]\n```\n\n**Attached copy**\n\n")
	u, err := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{
		"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(buf.Bytes()),
	}})
	if err != nil {
		return err
	}
	a.update(ctx, u)
	return nil
}
