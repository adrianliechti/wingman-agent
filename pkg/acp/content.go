package acp

import (
	"fmt"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

const skillsExpandedKey = "wingman/skillsExpanded"

// ContentToBlocks converts Wingman prompt content to ACP wire blocks.
func ContentToBlocks(input []harness.Content) []ContentBlock {
	out := make([]ContentBlock, 0, len(input))
	for _, c := range input {
		// harness.Content is not a tagged union: text and an attachment may be
		// carried by the same value. Preserve both when that happens.
		if c.Text != "" {
			block := TextBlock(c.Text)
			if c.SkillsExpanded {
				block.Text.Meta = Meta{skillsExpandedKey: true}
			}
			out = append(out, block)
		}
		if c.File != nil && c.File.Data != "" {
			if mime, data, ok := splitDataURL(c.File.Data); ok {
				out = append(out, ImageBlock(data, mime))
			}
		}
	}
	return out
}

// ContentFromBlocks converts supported ACP prompt blocks to Wingman content.
func ContentFromBlocks(blocks []ContentBlock) []harness.Content {
	out := make([]harness.Content, 0, len(blocks))
	for _, b := range blocks {
		switch {
		case b.Text != nil:
			expanded, _ := b.Text.Meta[skillsExpandedKey].(bool)
			out = append(out, harness.Content{Text: b.Text.Text, SkillsExpanded: expanded})
		case b.Image != nil:
			out = append(out, harness.Content{File: &harness.File{
				Data: fmt.Sprintf("data:%s;base64,%s", b.Image.MimeType, b.Image.Data),
			}})
		case b.ResourceLink != nil:
			out = append(out, harness.Content{Text: fmt.Sprintf("[Resource: %s]", b.ResourceLink.Uri)})
		}
	}
	return out
}

func splitDataURL(s string) (mime, data string, ok bool) {
	rest, found := strings.CutPrefix(s, "data:")
	if !found {
		return "", "", false
	}
	mime, data, ok = strings.Cut(rest, ";base64,")
	return mime, data, ok && mime != "" && data != ""
}
