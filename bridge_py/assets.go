package bridgeassets

import "embed"

//go:embed start.py server.py operations.py l2.py excel.py native_origin.py native_origin.c distribution/*
var Files embed.FS
