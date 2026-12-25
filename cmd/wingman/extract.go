package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/go-extract"
)

func extractCommand() *cli.Command {
	return &cli.Command{
		Name:         "extract",
		Usage:        "Extract text from a document (PDF, DOCX, XLSX, PPTX, ...)",
		ArgsUsage:    "PATH",
		ValidateArgs: cli.ExactArgs(1),
		Action:       runExtract,
	}
}

func runExtract(ctx context.Context, cmd *cli.Command) error {
	path := cmd.Args().First()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	doc, err := extract.Extract(ctx, extract.Input{
		Name: filepath.Base(path),
		Data: data,
	}, extract.Options{DiscardAttachmentData: true})
	if err != nil {
		return fmt.Errorf("extract %q: %w", path, err)
	}

	_, err = fmt.Fprintln(cmd.Writer, doc.Markdown)
	return err
}
