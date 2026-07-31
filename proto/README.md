# proto — module contract

`module.proto` is the single source of truth for the Core⇄module boundary.
The generated Go stubs under `gen/go/modulev1/` are the **only** thing a module
imports from Core; a module must never import `core/internal/*`.

## Regenerating the stubs

`gen/go/` is the fixed output path for this contract — nothing downstream
generates its own copy elsewhere.

Tools (versions this checkout was generated with):

```bash
# protoc: install the v27.3 release for your OS from
#   https://github.com/protocolbuffers/protobuf/releases
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.4.0
```

Generate (run from the repo root). `--go_opt=module` / `--go-grpc_opt=module`
strip the module prefix from the `go_package` import path so the files land at
`proto/gen/go/modulev1/`, matching the `go_package` option in `module.proto`:

```bash
protoc -I proto \
  --go_out=proto      --go_opt=module=nexuscore/proto \
  --go-grpc_out=proto --go-grpc_opt=module=nexuscore/proto \
  proto/module.proto
```

The generated header records protoc's version as `v5.27.3` on some builds and
`v27.3.0` on others. Those are the same release under protobuf's two numbering
schemes — the line moving is not a version drift, and it is the only difference
you should expect to see in a regeneration that changed nothing else.

## Compatibility

Once any of Parts D–H depends on this contract, changes are **additive only** —
new fields and new RPCs are fine; renumbering or removing fields is not.
