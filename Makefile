.PHONY: all proto-gen proto-lint test vet build

all: vet test

# Generates x/token/types/*.pb.go from proto/. Needs buf on the PATH; the
# protoc plugins run as Go tools declared in go.mod.
proto-gen:
	cd proto && buf dep update && buf generate --template buf.gen.gogo.yaml
	cp -r proto/github.com/IT-Kamianets/blockchain-rewards/* ./
	rm -rf proto/github.com

proto-lint:
	cd proto && buf lint

vet:
	go vet ./...

test:
	go test -race -cover ./...

build:
	go build ./...
