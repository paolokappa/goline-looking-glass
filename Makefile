.PHONY: build test check data setup clean

# one program, with nothing to install beside it
build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/looking-glass .

test:
	go test ./...

check:
	test -z "$$(gofmt -l .)"
	go vet ./...
	go test -race ./...

# names of the networks and places of the exchanges, from PeeringDB
data:
	python3 tools/peeringdb.py data

setup:
	test -f config.json || install -m 600 config.example.json config.json
	@echo "Now write your network and your routers in config.json"

clean:
	rm -rf build
