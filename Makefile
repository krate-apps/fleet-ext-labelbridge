.PHONY: build pack
build:
	mkdir -p bin
	go build -trimpath -o bin/labelbridge-worker ./cmd/labelbridge-worker

pack:
	bash scripts/pack.sh dist
