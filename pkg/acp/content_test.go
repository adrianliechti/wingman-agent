package acp

import (
	"encoding/json"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

func TestPromptContentRoundTrip(t *testing.T) {
	input := []harness.Content{
		{Text: "hello"},
		{File: &harness.File{Data: "data:image/png;base64,aGVsbG8="}},
	}

	blocks := ContentToBlocks(input)
	if len(blocks) != 2 || blocks[0].Text == nil || blocks[1].Image == nil {
		t.Fatalf("blocks = %+v", blocks)
	}

	got := ContentFromBlocks(blocks)
	if len(got) != 2 || got[0].Text != input[0].Text || got[1].File == nil || got[1].File.Data != input[1].File.Data {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestContentToBlocksPreservesTextAndImageFromOneContent(t *testing.T) {
	blocks := ContentToBlocks([]harness.Content{{
		Text: "describe this",
		File: &harness.File{Data: "data:image/png;base64,aGVsbG8="},
	}})
	if len(blocks) != 2 || blocks[0].Text == nil || blocks[0].Text.Text != "describe this" ||
		blocks[1].Image == nil || blocks[1].Image.Data != "aGVsbG8=" || blocks[1].Image.MimeType != "image/png" {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func TestContentToBlocksIgnoresMalformedAttachmentsWithoutDroppingText(t *testing.T) {
	blocks := ContentToBlocks([]harness.Content{{
		Text: "keep me",
		File: &harness.File{Data: "not-a-data-url"},
	}})
	if len(blocks) != 1 || blocks[0].Text == nil || blocks[0].Text.Text != "keep me" {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func TestContentFromBlocksKeepsResourceLinks(t *testing.T) {
	got := ContentFromBlocks([]ContentBlock{
		ResourceLinkBlock("docs", "file:///workspace/docs.md"),
	})
	if len(got) != 1 || got[0].Text != "[Resource: file:///workspace/docs.md]" {
		t.Fatalf("resource content = %+v", got)
	}
}

func TestSkillExpansionSurvivesACPForwarding(t *testing.T) {
	input := []harness.Content{{Text: "/review", SkillsExpanded: true}, {Text: "instructions", Hidden: true}}
	wire, err := json.Marshal(ContentToBlocks(input))
	if err != nil {
		t.Fatal(err)
	}
	var blocks []ContentBlock
	if err := json.Unmarshal(wire, &blocks); err != nil {
		t.Fatal(err)
	}
	got := ContentFromBlocks(blocks)
	if len(got) != 2 || !got[0].SkillsExpanded || got[1].SkillsExpanded {
		t.Fatalf("forwarded skill = %+v", got)
	}
}
