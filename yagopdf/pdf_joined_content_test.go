package yagopdf

import "testing"

func TestPDFTextOperationsContinueAcrossContentStreams(t *testing.T) {
	for _, test := range []struct {
		name          string
		first, second string
	}{
		{"shown array", "BT [(Model A)] TJ 0 -12 Td [(Model B)]", "TJ 0 -12 Td [(Model C)] TJ ET"},
		{"open array", "BT [(Model A)] TJ 0 -12 Td [(Model)", "( B)] TJ 0 -12 Td [(Model C)] TJ ET"},
		{"shown string", "BT (Model A) Tj 0 -12 Td (Model B)", "Tj 0 -12 Td (Model C) Tj ET"},
		{"line movement", "BT (Model A) Tj 0", "-12 Td (Model B) Tj 0 -12 Td (Model C) Tj ET"},
		{"adjacent operators", "BT (Model A) Tj 0 -12 Td (Model B) Tj T*", "T* (Model C) Tj ET"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := newSyntheticPDF().
				page(1, "/Contents "+contentsArray(2, 3)).
				rawStream(2, "", test.first).
				rawStream(3, "", test.second).
				finished()
			document, readable := ReadPDF(body)
			if !readable || document.Text != "Model A\nModel B\nModel C" {
				t.Fatalf("split operation text = %t %q", readable, document.Text)
			}
		})
	}
}

func TestPDFTextOperationsStopAtPageBoundary(t *testing.T) {
	body := newSyntheticPDF().
		page(1, "/Contents "+contentsArray(2)).
		rawStream(2, "", "BT (First page words) Tj [(dangling words)]").
		page(3, "/Contents "+contentsArray(4)).
		rawStream(4, "", "TJ BT (Next page words) Tj ET").
		finished()
	document, readable := ReadPDF(body)
	if !readable || document.Text != "First page wordsNext page words" {
		t.Fatalf("page boundary text = %t %q", readable, document.Text)
	}
}

func TestPDFTextOperationsStopAtUnreadableContentStream(t *testing.T) {
	body := newSyntheticPDF().
		page(1, "/Contents "+contentsArray(2, 3, 4)).
		rawStream(2, "", "BT (Readable words) Tj [(dangling words)").
		rawStream(3, "/Filter /DCTDecode", "unreadable").
		rawStream(4, "", "] TJ ( remain readable) Tj ET").
		finished()
	document, readable := ReadPDF(body)
	if !readable || document.Text != "Readable words remain readable" {
		t.Fatalf("unreadable stream text = %t %q", readable, document.Text)
	}
}
