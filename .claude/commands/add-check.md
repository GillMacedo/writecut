Add this case to what writecut reports: $ARGUMENTS

1. Show it happens with net/http first: add the case to `examples/chat` (or a new example module) with a test in that module that starts the real server with a short WriteTimeout and shows the cut, and run `go test ./...` there. Add the correct version to `examples/healthy`, which must stay quiet and read every stream whole.
2. Change `plugin/scripts/analyze.go` (what a function body does) or `plugin/scripts/check.go` (the walk from a server and the messages). A library handler goes in `sinkFor`, and only after a test with the real library shows the cut.
3. Add unit tests in `plugin/scripts/writecut_test.go`, including a quiet version, and update `tests/integration_test.go`.
4. Run writecut on a few open-source Go services and check every new finding by hand before claiming it in the README.
5. Add the kind to the README table and to `CHANGELOG.md`, then run `make test`.
