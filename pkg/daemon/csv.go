package daemon

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"origin-mcp/pkg/csvprep"
	"origin-mcp/pkg/gate"
)

type csvFiles struct {
	ready []string
}

func (f *csvFiles) close() {
	for _, path := range f.ready {
		// Origin may already have claimed the file by renaming it.
		_ = os.Remove(path)
	}
}

func csvIOError() *gate.Error {
	return gate.Reject("csv_staging_failed", "Could not publish the normalized CSV.", gate.CSVContract, true,
		"check the local temporary directory and available space")
}

func (f *csvFiles) prepare(ctx context.Context, path string, options csvprep.Options, dryRun bool) (map[string]any, *csvprep.Summary, error) {
	input, err := os.Open(path)
	if err != nil {
		return nil, nil, gate.Reject("path_denied", "CSV is not readable.", gate.CSVContract, false,
			"choose a readable CSV under an allowed root")
	}
	defer input.Close()
	var destination io.Writer = io.Discard
	var temp *os.File
	if !dryRun {
		temp, err = os.CreateTemp("", "origin-mcp-csv-*.part")
		if err != nil {
			return nil, nil, csvIOError()
		}
		defer os.Remove(temp.Name())
		destination = temp
	}
	summary, err := csvprep.Prepare(ctx, input, destination, options)
	var closeErr error
	if temp != nil {
		closeErr = temp.Close()
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return nil, nil, gate.Reject("request_cancelled", "CSV preparation was cancelled.", gate.CSVContract, true,
			"retry when ready")
	case errors.Is(err, csvprep.ErrSize):
		return nil, nil, gate.Reject("size_limit", err.Error(), gate.CSVContract, false, "narrow the CSV source")
	case err != nil:
		var fileError *os.PathError
		if errors.As(err, &fileError) {
			return nil, nil, csvIOError()
		}
		return nil, nil, gate.Reject("contract_invalid", err.Error(), gate.CSVContract, false,
			"check CSV quoting, encoding, header and field counts")
	case closeErr != nil:
		return nil, nil, csvIOError()
	case dryRun:
		return nil, &summary, nil
	}
	ready := strings.TrimSuffix(temp.Name(), ".part") + ".ready.csv"
	if err := os.Rename(temp.Name(), ready); err != nil {
		return nil, nil, csvIOError()
	}
	f.ready = append(f.ready, ready)
	return map[string]any{"path": ready, "rows": summary.Rows, "cols": summary.Cols,
		"last_nonempty_row": summary.LastNonemptyRow}, &summary, nil
}

func (f *csvFiles) prepareAction(ctx context.Context, action *gate.Upstream, options *csvprep.Options, dryRun bool) (*csvprep.Summary, error) {
	if action.Method != gate.NativeCSVMethod {
		return nil, nil
	}
	if options == nil {
		options = &csvprep.Options{}
	}
	prepared, summary, err := f.prepare(ctx, action.Kwargs["path"].(string), *options, dryRun)
	if err != nil || dryRun {
		return summary, err
	}
	for _, key := range []string{"book_name", "sheet_name"} {
		if value, ok := action.Kwargs[key]; ok {
			prepared[key] = value
		}
	}
	action.Kwargs = prepared
	return summary, nil
}
