package catalogdata

import (
	"context"
	"embed"

	"origin-mcp/pkg/catalog"
)

//go:embed origin-2027.sqlite
var bundled embed.FS

func Open(ctx context.Context) (*catalog.Catalog, error) {
	return catalog.OpenFS(ctx, bundled, "origin-2027.sqlite")
}
