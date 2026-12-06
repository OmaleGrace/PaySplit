package transactions

import (
	"bytes"
	"testing"
)

func TestBuildStatementPDF(t *testing.T) {
	pdf := buildStatementPDF([]string{"PaySplit Statement", "Reference (test)\\value"})
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) {
		t.Fatal("missing PDF header")
	}
	if !bytes.Contains(pdf, []byte("xref")) {
		t.Fatal("missing xref table")
	}
	if !bytes.HasSuffix(bytes.TrimSpace(pdf), []byte("%%EOF")) {
		t.Fatal("missing PDF EOF marker")
	}
}
