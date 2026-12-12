package csvprep

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

func TestPrepareNormalizesEncodingsAndQuotedRecords(t *testing.T) {
	input := "# instrument: Q36\r\n名称,读数\r\n\"试样\r\nA\",2\r\n试样B,NaN\r\n试样C,4\r\n试样D,\r\n"
	gbk, err := simplifiedchinese.GBK.NewEncoder().String(input)
	if err != nil {
		t.Fatal(err)
	}
	utf16, err := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder().String(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, data, encoding string }{
		{"utf-8 BOM", "\xef\xbb\xbf" + input, ""},
		{"GBK", gbk, "gbk"},
		{"UTF-16 BE", utf16, "auto"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var output bytes.Buffer
			summary, err := Prepare(t.Context(), strings.NewReader(c.data), &output, Options{Encoding: c.encoding})
			if err != nil {
				t.Fatal(err)
			}
			want := "名称,读数\n\"试样\nA\",2\n试样B,NaN\n试样C,4\n试样D,\n"
			if output.String() != want || summary.Rows != 4 || summary.Cols != 2 || summary.Skipped != 1 {
				t.Fatalf("output %q, summary %+v", output.String(), summary)
			}
			col := summary.Columns[1]
			if summary.Columns[0].Text != 4 || col.Label != "读数" || col.Numeric != 2 || col.NaN != 1 || col.Missing != 1 ||
				*col.Min != 2 || *col.Max != 4 || *col.Mean != 3 {
				t.Fatalf("unexpected statistics: %+v", summary.Columns)
			}
		})
	}
}

func TestPrepareExplicitMetadataAndLimits(t *testing.T) {
	skip := 1
	input := "Instrument ID,123,2026\n# X,Y\n1,2\n"
	if _, err := Prepare(t.Context(), strings.NewReader(input), io.Discard, Options{}); err == nil {
		t.Fatal("unmarked metadata succeeded without an explicit skip")
	}
	result, err := Prepare(t.Context(), strings.NewReader(input), io.Discard, Options{Skip: &skip})
	if err != nil || result.Columns[0].Label != "# X" {
		t.Fatalf("explicit metadata: %+v, %v", result, err)
	}
	for _, input := range []string{
		"X,Y\n" + strings.Repeat("1,2\n", MaxRows+1),
		"X\n" + strings.Repeat("1", MaxBytes),
	} {
		if _, err := Prepare(t.Context(), strings.NewReader(input), io.Discard, Options{}); !errors.Is(err, ErrSize) {
			t.Fatalf("expected size limit, got %v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Prepare(ctx, strings.NewReader("X\n1\n"), io.Discard, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestPreparePreservesEmptySingleColumnRecord(t *testing.T) {
	const input = "X\n1\n\"\"\n3\n"
	var output strings.Builder
	summary, err := Prepare(t.Context(), strings.NewReader(input), &output, Options{})
	if err != nil || output.String() != input || summary.Rows != 3 || summary.Columns[0].Missing != 1 {
		t.Fatalf("output = %q, summary = %+v, err = %v", output.String(), summary, err)
	}
}
