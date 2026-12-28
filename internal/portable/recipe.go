package portable

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// SectionRecipe holds the environment recipe, ~/.cloudfield/environment.sh.
const SectionRecipe = "recipe"

// Recipe is the environment recipe: Lines joined with "\n" are the
// script's bytes, whose SHA-256 is SHA256.
type Recipe struct {
	SHA256 string   `json:"sha256"`
	Lines  []string `json:"lines"`
}

// NewRecipe is content as the recipe section.
func NewRecipe(content []byte) *Recipe {
	sum := sha256.Sum256(content)
	return &Recipe{SHA256: hex.EncodeToString(sum[:]), Lines: strings.Split(string(content), "\n")}
}

// Content is the script's bytes.
func (r *Recipe) Content() []byte { return []byte(strings.Join(r.Lines, "\n")) }

// Control names the first control character in text other than tab or
// newline, or bidirectional control, by line and column, never quoting it:
// a carriage return, a terminal escape or a reordering can hide a line
// from the person who reads the recipe.
// It is empty when there is none.
func Control(text string) string {
	for i, line := range strings.Split(text, "\n") {
		for col, r := range []rune(line) {
			if r < 0x20 && r != '\t' || r >= 0x7f && r <= 0x9f {
				return fmt.Sprintf("control character at %d:%d; Cloudfield carries only text you can read", i+1, col+1)
			}
			if r == 0x61c || r == 0x200e || r == 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
				return fmt.Sprintf("bidirectional control at %d:%d; Cloudfield carries only text you can read", i+1, col+1)
			}
		}
	}
	return ""
}

// SetRecipe adds content as the recipe unless it is binary, holds a
// control character or the scanner finds something in it, which leaves it
// out as item.
func (f *File) SetRecipe(item string, content []byte) {
	if Binary(content) {
		f.Leave(item, "binary file")
		return
	}
	if reason := Control(string(content)); reason != "" {
		f.Leave(item, reason)
		return
	}
	if f.clean(item, Secret(string(content))) {
		f.Recipe = NewRecipe(content)
	}
}

// checkRecipe refuses a recipe whose lines do not match its SHA-256.
func checkRecipe(r *Recipe) error {
	if r != nil && NewRecipe(r.Content()).SHA256 != r.SHA256 {
		return errors.New("the export file's recipe does not match its sha256")
	}
	return nil
}
