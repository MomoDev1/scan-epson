package main

import (
	"bytes"
	"fmt"
	"image/color"
	"image/jpeg"
	"strings"
)

type page struct {
	jpeg []byte
	w, h int
	gray bool
	dpi  int
}

func newPage(data []byte, dpi int) (page, error) {
	img, err := jpeg.Decode(bytes.NewReader(data)) // décodage complet : détecte une image tronquée
	if err != nil {
		return page{}, fmt.Errorf("image reçue invalide : %w", err)
	}
	b := img.Bounds()
	return page{data, b.Dx(), b.Dy(), img.ColorModel() == color.GrayModel, dpi}, nil
}

// buildPDF assemble les pages en intégrant les JPEG tels quels, sans recompression.
func buildPDF(pages []page) []byte {
	var out bytes.Buffer
	var offsets []int
	obj := func(format string, args ...any) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n", len(offsets))
		fmt.Fprintf(&out, format, args...)
		out.WriteString("\nendobj\n")
	}

	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	var kids strings.Builder
	for i := range pages {
		fmt.Fprintf(&kids, "%d 0 R ", 3+i*3)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Count %d /Kids [ %s] >>", len(pages), kids.String())
	for i, p := range pages {
		n := 3 + i*3
		w := float64(p.w) * 72 / float64(p.dpi)
		h := float64(p.h) * 72 / float64(p.dpi)
		cs := "/DeviceRGB"
		if p.gray {
			cs = "/DeviceGray"
		}
		content := fmt.Sprintf("q %.2f 0 0 %.2f 0 0 cm /Im0 Do Q", w, h)
		obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Contents %d 0 R /Resources << /XObject << /Im0 %d 0 R >> >> >>", w, h, n+1, n+2)
		obj("<< /Length %d >>\nstream\n%s\nendstream", len(content), content)
		obj("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n%s\nendstream",
			p.w, p.h, cs, len(p.jpeg), p.jpeg)
	}

	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.Bytes()
}
