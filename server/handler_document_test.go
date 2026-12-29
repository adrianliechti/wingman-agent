package server

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image/png"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Minimal, two-page Office files shared by the HTTP and browser tests.
func previewOffice(t testing.TB, ext string) []byte {
	t.Helper()
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	const relationships = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`
	const sheetNS = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
	files := map[string]string{}
	var main, mime string
	switch ext {
	case "docx":
		main, mime = "word/document.xml", "wordprocessingml.document"
		files[main] = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>Introduction</w:t></w:r></w:p>
<w:p><w:r><w:br w:type="page"/></w:r></w:p><w:p><w:r><w:t>Conclusion</w:t></w:r></w:p>
<w:sectPr><w:pgSz w:w="7200" w:h="9600"/></w:sectPr></w:body></w:document>`
	case "xlsx":
		main, mime = "xl/workbook.xml", "spreadsheetml.sheet"
		files[main] = `<workbook ` + sheetNS + ` xmlns:r="` + rel + `"><sheets><sheet name="North" sheetId="1" r:id="a"/><sheet name="South" sheetId="2" r:id="b"/></sheets></workbook>`
		files["xl/_rels/workbook.xml.rels"] = relationships + `<Relationship Id="a" Type="` + rel + `/worksheet" Target="worksheets/1.xml"/><Relationship Id="b" Type="` + rel + `/worksheet" Target="worksheets/2.xml"/></Relationships>`
		for i, value := range []string{"Oslo", "Bern"} {
			files[fmt.Sprintf("xl/worksheets/%d.xml", i+1)] = `<worksheet ` + sheetNS + `><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>` + value + `</t></is></c></row></sheetData></worksheet>`
		}
	case "pptx":
		main, mime = "ppt/presentation.xml", "presentationml.presentation"
		const ns = `xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="` + rel + `"`
		files[main] = `<p:presentation ` + ns + `><p:sldIdLst><p:sldId id="256" r:id="a"/><p:sldId id="257" r:id="b"/></p:sldIdLst><p:sldSz cx="9144000" cy="5143500"/></p:presentation>`
		files["ppt/_rels/presentation.xml.rels"] = relationships + `<Relationship Id="a" Type="` + rel + `/slide" Target="slides/1.xml"/><Relationship Id="b" Type="` + rel + `/slide" Target="slides/2.xml"/></Relationships>`
		for i, value := range []string{"Departures", "Arrivals"} {
			files[fmt.Sprintf("ppt/slides/%d.xml", i+1)] = `<p:sld ` + ns + `><p:cSld><p:spTree><p:sp><p:nvSpPr><p:cNvPr id="2" name="Title"/></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="500000" y="500000"/><a:ext cx="4800000" cy="1500000"/></a:xfrm><a:prstGeom prst="rect"/><a:solidFill><a:srgbClr val="88CCFF"/></a:solidFill></p:spPr>
<p:txBody><a:bodyPr/><a:p><a:r><a:t>` + value + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
		}
	default:
		t.Fatal("invalid fixture type")
	}
	files["[Content_Types].xml"] = `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Override PartName="/` + main + `" ContentType="application/vnd.openxmlformats-officedocument.` + mime + `.main+xml"/></Types>`
	files["_rels/.rels"] = relationships + `<Relationship Id="root" Type="` + rel + `/officeDocument" Target="` + main + `"/></Relationships>`
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, value := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDocumentPreview(t *testing.T) {
	files := map[string]string{
		"report.docx":  string(previewOffice(t, "docx")),
		"cities.xlsx":  string(previewOffice(t, "xlsx")),
		"flights.pptx": string(previewOffice(t, "pptx")),
		"ticket.pdf":   string(previewPDF("Ticket")),
	}
	app, _ := newWorkspaceTestApp(t, files)
	web := httptest.NewServer(scopedTestHandler(app))
	defer web.Close()
	for name, want := range map[string][]string{
		"report.docx":           {"Introduction", "Conclusion"},
		"cities.xlsx":           {"Oslo", "Bern"},
		"flights.pptx":          {"Departures", "Arrivals"},
		"ticket.pdf":            {"Ticket"},
		"session.pptx&upload=1": {"Departures", "Arrivals"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(web.URL, "http")+"/api/workspace/document?path="+name, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			conn.SetReadLimit(8 << 20)
			if strings.Contains(name, "upload") {
				if err := conn.Write(ctx, websocket.MessageBinary, []byte(files["flights.pptx"])); err != nil {
					t.Fatal(err)
				}
			}
			var info struct {
				Pages  []documentSize
				Sheets []string
				Error  string
			}
			if err := wsjson.Read(ctx, conn, &info); err != nil {
				t.Fatal(err)
			}
			if len(info.Pages) != len(want) {
				t.Fatalf("document info: %+v", info)
			}
			if name == "cities.xlsx" && !slices.Equal(info.Sheets, []string{"North", "South"}) {
				t.Fatalf("sheets: %q", info.Sheets)
			}
			for i, expected := range want {
				if err := wsjson.Write(ctx, conn, tileRequest{Page: i}); err != nil {
					t.Fatal(err)
				}
				var tile documentTile
				if err := wsjson.Read(ctx, conn, &tile); err != nil {
					t.Fatal(err)
				}
				if _, err := png.DecodeConfig(bytes.NewReader(tile.Image)); err != nil {
					t.Fatal(err)
				}
				var text strings.Builder
				for _, s := range tile.Text {
					text.WriteString(s.Value)
				}
				if !strings.Contains(text.String(), expected) {
					t.Errorf("page %d size %+v, got %q, want %q", i, tile.documentSize, text.String(), expected)
				}
			}
		})
	}
}
func previewPDF(text string) []byte {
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
