.PHONY: test lint demo

RUN = go run ./plugin/scripts

test:
	test -z "$$(gofmt -l plugin tests examples/chat examples/healthy examples/mcp/main.go examples/mcp/main_test.go)"
	go vet ./...
	go test -race -count=1 ./...

lint:
	claude plugin validate ./plugin --strict
	claude plugin validate . --strict

# chat and mcp have findings, so -fail exits 1 there. healthy must stay
# quiet under -fail. The cut file must be refused with exit 3.
demo:
	$(RUN) examples/chat
	sh plugin/scripts/run.sh -fail examples/chat > /dev/null || test $$? -eq 1
	sh plugin/scripts/run.sh -fail examples/mcp > /dev/null || test $$? -eq 1
	$(RUN) -fail examples/healthy
	sh plugin/scripts/run.sh -fail examples/testdata/cut > /dev/null || test $$? -eq 3
