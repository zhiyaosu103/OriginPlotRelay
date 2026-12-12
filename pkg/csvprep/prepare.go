package csvprep

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

const (
	MaxBytes      = 16 << 20
	MaxRows       = 100_000
	MaxColumns    = 256
	MaxCells      = 1_000_000
	MaxHeaderSkip = 32
	MaxLabelBytes = 256
)

var ErrSize = errors.New("CSV exceeds the byte, row, column, label or cell limit")

type Options struct {
	Encoding string `json:"encoding,omitempty" jsonschema:"CSV input encoding: auto, utf-8 or gbk."`
	Skip     *int   `json:"skip_records,omitempty" jsonschema:"Number of leading CSV records before the header, from 0 to 32."`
}

func (o Options) Validate() error {
	switch o.Encoding {
	case "", "auto", "utf-8", "gbk":
	default:
		return fmt.Errorf("unsupported CSV encoding %q", o.Encoding)
	}
	if o.Skip != nil && (*o.Skip < 0 || *o.Skip > MaxHeaderSkip) {
		return fmt.Errorf("skip_records must be between 0 and %d", MaxHeaderSkip)
	}
	return nil
}

type Column struct {
	Label   string   `json:"label"`
	Numeric int      `json:"numeric_count"`
	Missing int      `json:"missing_count"`
	NaN     int      `json:"nan_count"`
	Text    int      `json:"text_count"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Mean    *float64 `json:"mean,omitempty"`
}

type Summary struct {
	Rows            int      `json:"row_count"`
	Cols            int      `json:"col_count"`
	Skipped         int      `json:"skipped_records"`
	Columns         []Column `json:"columns"`
	LastNonemptyRow int      `json:"-"`
}

func (c *Column) observe(cell string) bool {
	value := strings.TrimSpace(cell)
	if value == "" {
		c.Missing++
		return false
	}
	n, err := strconv.ParseFloat(value, 64)
	switch {
	case err != nil || math.IsInf(n, 0):
		c.Text++
	case math.IsNaN(n):
		c.NaN++
		return false
	case c.Numeric == 0:
		min, max, mean := n, n, n
		c.Min, c.Max, c.Mean = &min, &max, &mean
		c.Numeric++
	default:
		c.Numeric++
		*c.Min = min(*c.Min, n)
		*c.Max = max(*c.Max, n)
		count := float64(c.Numeric)
		delta := n - *c.Mean
		if math.IsInf(delta, 0) {
			*c.Mean += n/count - *c.Mean/count
		} else {
			*c.Mean += delta / count
		}
	}
	return true
}

func decode(source io.Reader, encoding string) (io.Reader, error) {
	buffer := bufio.NewReader(source)
	prefix, err := buffer.Peek(3)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	switch encoding {
	case "", "auto":
		if len(prefix) >= 2 && (string(prefix[:2]) == "\xff\xfe" || string(prefix[:2]) == "\xfe\xff") {
			return unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder().Reader(buffer), nil
		}
	case "utf-8":
	case "gbk":
		return simplifiedchinese.GBK.NewDecoder().Reader(buffer), nil
	default:
		return nil, fmt.Errorf("unsupported CSV encoding %q", encoding)
	}
	if string(prefix) == "\xef\xbb\xbf" {
		_, _ = buffer.Discard(3)
	}
	return buffer, nil
}

type boundedOutput struct {
	writer io.Writer
	bytes  int
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > MaxBytes-w.bytes {
		return 0, ErrSize
	}
	n, err := w.writer.Write(p)
	w.bytes += n
	return n, err
}

// Prepare emits UTF-8 CSV with LF record separators. Only the current record
// and one accumulator per column are needed, independent of the number of rows.
func Prepare(ctx context.Context, input io.Reader, output io.Writer, options Options) (Summary, error) {
	if err := options.Validate(); err != nil {
		return Summary{}, err
	}
	limited := &io.LimitedReader{R: input, N: MaxBytes + 1}
	source, err := decode(limited, options.Encoding)
	if err != nil {
		return Summary{}, err
	}
	reader := csv.NewReader(source)
	reader.ReuseRecord = true
	reader.FieldsPerRecord = -1
	limitedOutput := &boundedOutput{writer: output}
	writer := csv.NewWriter(limitedOutput)
	var summary Summary
	for {
		if err := ctx.Err(); err != nil {
			return Summary{}, err
		}
		fields, err := reader.Read()
		if limited.N == 0 {
			return Summary{}, ErrSize
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Summary{}, err
		}
		for _, field := range fields {
			if !utf8.ValidString(field) || strings.ContainsRune(field, 0) {
				return Summary{}, errors.New("invalid CSV text encoding")
			}
		}
		if summary.Cols == 0 {
			marked := options.Skip == nil && len(fields) == 1 && strings.HasPrefix(strings.TrimSpace(fields[0]), "#")
			if options.Skip != nil && summary.Skipped < *options.Skip || marked {
				if summary.Skipped >= MaxHeaderSkip {
					return Summary{}, errors.New("too many leading CSV metadata records")
				}
				summary.Skipped++
				continue
			}
			if len(fields) > MaxColumns {
				return Summary{}, ErrSize
			}
			summary.Cols = len(fields)
			summary.Columns = make([]Column, summary.Cols)
			for index, field := range fields {
				if len(field) > MaxLabelBytes {
					return Summary{}, ErrSize
				}
				summary.Columns[index].Label = field
			}
		} else {
			if len(fields) != summary.Cols {
				return Summary{}, fmt.Errorf("CSV data row %d has %d columns, expected %d; set skip_records for unmarked metadata", summary.Rows+1, len(fields), summary.Cols)
			}
			summary.Rows++
			if summary.Rows > MaxRows || summary.Rows*summary.Cols > MaxCells {
				return Summary{}, ErrSize
			}
			for index, field := range fields {
				if summary.Columns[index].observe(field) {
					summary.LastNonemptyRow = summary.Rows
				}
			}
		}
		if len(fields) == 1 && fields[0] == "" {
			// An unquoted empty record is skipped by CSV readers.
			writer.Flush()
			if err := writer.Error(); err != nil {
				return Summary{}, err
			}
			if _, err := io.WriteString(limitedOutput, "\"\"\n"); err != nil {
				return Summary{}, err
			}
			continue
		}
		if err := writer.Write(fields); err != nil {
			return Summary{}, err
		}
	}
	if summary.Rows == 0 {
		return Summary{}, errors.New("CSV requires a header and at least one data row")
	}
	writer.Flush()
	return summary, writer.Error()
}
