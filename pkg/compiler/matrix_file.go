package compiler

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"origin-mcp/pkg/state"
	"os"
	"strconv"
	"strings"
)

const MaxMatrixBytes = 2 << 20

func (c *compileState) filePath(ref any) string {
	if t, ok := ref.(state.Target); ok {
		return t.Path
	}
	id := fromStep.FindStringSubmatch(ref.(string))[1]
	for _, s := range c.plan.Instructions {
		if s.ID == id {
			return s.Params["path"].(string)
		}
	}
	return ""
}

// Read once so validation and execution bind exactly the same bytes.
func readMatrixCSV(path, digest string, mask bool) ([][]*float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open matrix input")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxMatrixBytes+1))
	if err != nil || len(raw) > MaxMatrixBytes || !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(raw)), digest) {
		return nil, errors.New("matrix file exceeds 2 MiB or SHA-256 changed")
	}
	lines := strings.SplitN(strings.TrimSuffix(strings.TrimPrefix(string(raw), "\uFEFF"), "\n"), "\n", 257)
	if len(lines) > 256 {
		return nil, errors.New("too many matrix rows")
	}
	data := make([][]*float64, len(lines))
	for i, line := range lines {
		fields := strings.SplitN(line, ",", 257)
		if len(fields) > 256 || len(lines)*len(fields) > 40000 {
			return nil, errors.New("matrix column or cell limit exceeded")
		}
		data[i] = make([]*float64, len(fields))
		for j, field := range fields {
			field = strings.TrimSpace(field)
			if mask && field == "" {
				continue
			}
			value, err := strconv.ParseFloat(field, 64)
			if err != nil || !finite(&value) {
				return nil, fmt.Errorf("non-numeric matrix cell at row %d column %d", i+1, j+1)
			}
			data[i][j] = &value
		}
	}
	return data, nil
}
