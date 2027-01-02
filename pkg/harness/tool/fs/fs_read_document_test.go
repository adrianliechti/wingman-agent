package fs

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestReadToolReadsDocumentAsMarkdown(t *testing.T) {
	dir := t.TempDir()
	writeTestDOCX(t, filepath.Join(dir, "report.docx"), []string{"Alpha", "Beta", "Gamma"})

	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	tl := ReadTool(root)
	result, err := tl.Execute(context.Background(), map[string]any{"file_path": "report.docx"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content.Text(), "1\tAlpha") || !strings.Contains(result.Content.Text(), "3\tBeta") {
		t.Fatalf("content = %q", result.Content.Text())
	}
	if result.Metadata["format"] != "docx" || result.Metadata["file_path"] != "report.docx" {
		t.Fatalf("metadata = %#v", result.Metadata)
	}
	if got := tl.Effect(nil); got != tool.EffectReadOnly {
		t.Fatalf("read effect = %q, want %q", got, tool.EffectReadOnly)
	}

	window, err := tl.Execute(context.Background(), map[string]any{
		"file_path": "report.docx",
		"offset":    3,
		"limit":     1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(window.Content.Text(), "3\tBeta") || strings.Contains(window.Content.Text(), "Alpha") {
		t.Fatalf("window = %q", window.Content.Text())
	}
}

func TestReadToolKeepsEmbeddedPDFSignaturesAsText(t *testing.T) {
	dir := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	for _, tc := range []struct{ name, content, want string }{
		{"detector.go", "package fs\nvar signature = []byte(\"%PDF-\")\n", "2\tvar signature = []byte(\"%PDF-\")"},
		{"fixture.go", "package fs\nvar header = \"%PDF-1.7\\n\"\n", "2\tvar header = \"%PDF-1.7\\n\""},
		{"README.md", "PDF header example:\n```\n%PDF-1.7\n```\n", "3\t%PDF-1.7"},
		{"notes", "A PDF starts with %PDF-1.7.\n", "1\tA PDF starts with %PDF-1.7."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			result, err := ReadTool(root).Execute(t.Context(), map[string]any{"file_path": tc.name})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(result.Content.Text(), tc.want) || result.Metadata["format"] != nil {
				t.Fatalf("read text = %+v", result)
			}
		})
	}
}

func TestReadToolReadsPDFAsMarkdown(t *testing.T) {
	dir := t.TempDir()

	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	for _, name := range []string{"report.pdf", "report", "report.bin"} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, name), buildTestPDF("PDF report text"), 0o644); err != nil {
				t.Fatal(err)
			}
			result, err := ReadTool(root).Execute(t.Context(), map[string]any{
				"file_path": name,
				"offset":    1,
				"limit":     1,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(result.Content.Text(), "1\tPDF report text") {
				t.Fatalf("content = %q", result.Content.Text())
			}
			if result.Metadata["format"] != "pdf" {
				t.Fatalf("metadata = %#v", result.Metadata)
			}
		})
	}
}

func TestReadToolSniffsDocumentsBeforeTextSizeThreshold(t *testing.T) {
	dir := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "report"), buildTestPDF("PDF report text"), 0644); err != nil {
		t.Fatal(err)
	}
	result, err := readTool(root, nil, 1, nil, nil).Execute(t.Context(), map[string]any{"file_path": "report"})
	if err != nil || result.Metadata["format"] != "pdf" || !strings.Contains(result.Content.Text(), "PDF report text") {
		t.Fatalf("document read = %+v, err = %v", result, err)
	}
}

func TestReadToolReportsMalformedDocuments(t *testing.T) {
	dir := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, tc := range []struct{ name, data string }{
		{"broken.pdf", "%PDF-1.7\n"},
		// Without a ZIP signature, the extension must still select the document reader.
		{"broken.odt", "incomplete"},
		{"broken.ods", "incomplete"},
		{"broken.odp", "incomplete"},
		{"broken.EPUB", "incomplete"},
	} {
		if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(tc.data), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadTool(root).Execute(t.Context(), map[string]any{"file_path": tc.name}); err == nil || !strings.Contains(err.Error(), "read document") {
			t.Errorf("%s error = %v", tc.name, err)
		}
	}
}

func TestReadToolReadsRTFAsMarkdown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "report.rtf"), []byte(`{\rtf1\ansi RTF report\par Second line}`), 0o644); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	result, err := ReadTool(root).Execute(context.Background(), map[string]any{"file_path": "report.rtf"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content.Text(), "1\tRTF report") || !strings.Contains(result.Content.Text(), "2\tSecond line") {
		t.Fatalf("content = %q", result.Content.Text())
	}
	if result.Metadata["format"] != "rtf" {
		t.Fatalf("metadata = %#v", result.Metadata)
	}
}

func TestReadToolReadsOfficeTemplateAsMarkdown(t *testing.T) {
	dir := t.TempDir()
	writeTestDOCX(t, filepath.Join(dir, "report.dotx"), []string{"Template text"})

	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	result, err := ReadTool(root).Execute(context.Background(), map[string]any{"file_path": "report.dotx"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content.Text(), "1\tTemplate text") {
		t.Fatalf("content = %q", result.Content.Text())
	}
	if result.Metadata["format"] != "docx" || result.Metadata["media_type"] != "application/vnd.openxmlformats-officedocument.wordprocessingml.template" {
		t.Fatalf("metadata = %#v", result.Metadata)
	}
}

func TestReadToolCapsDocumentOutput(t *testing.T) {
	dir := t.TempDir()
	writeTestDOCX(t, filepath.Join(dir, "large.docx"), []string{strings.Repeat("x", DefaultMaxBytes+1024)})

	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	result, err := ReadTool(root).Execute(context.Background(), map[string]any{"file_path": "large.docx"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content.Text(), "48KB cap reached") {
		t.Fatalf("result was not capped: %d bytes", len(result.Content.Text()))
	}
	if len(result.Content.Text()) > DefaultMaxBytes+256 {
		t.Fatalf("capped result is unexpectedly large: %d bytes", len(result.Content.Text()))
	}
}

func writeTestDOCX(t *testing.T, path string, paragraphs []string) {
	t.Helper()
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	parts := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/></Types>`,
		"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rDoc" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
	}
	var document strings.Builder
	document.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, paragraph := range paragraphs {
		document.WriteString(`<w:p><w:r><w:t>`)
		document.WriteString(paragraph)
		document.WriteString(`</w:t></w:r></w:p>`)
	}
	document.WriteString(`</w:body></w:document>`)
	parts["word/document.xml"] = document.String()

	for name, content := range parts {
		part, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func buildTestPDF(text string) []byte {
	content := fmt.Sprintf("BT\n/F1 18 Tf\n72 720 Td\n(%s) Tj\nET\n", strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)").Replace(text))
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, object := range objects {
		offsets[i+1] = pdf.Len()
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return pdf.Bytes()
}

func TestReadParquetWindow(t *testing.T) {
	data, err := os.ReadFile("../../../../internal/parquet/testdata/pages.parquet")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "departures.parquet"), data, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	result, err := ReadTool(root).Execute(t.Context(), map[string]any{"file_path": "departures.parquet", "offset": 336776, "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Content.Text(); !strings.Contains(got, "336776\t[\"omega\"") || !strings.Contains(got, "marker") || result.Metadata["format"] != "parquet" {
		t.Fatalf("unexpected Parquet result: %s", got)
	}
}
