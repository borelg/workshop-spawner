.PHONY: build test race vet js-test snap demo clean

build:
	go build -o workshop-spawner .

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

js-test:
	@if [ -d tests/js ]; then node --test tests/js/*.test.mjs; else echo "tests/js not present; skipping"; fi

snap:
	snapcraft pack

demo:
	WS_DEMO=1 go test ./internal/server -run TestDemoScreenshots -v -count=1 -timeout 0

clean:
	rm -f workshop-spawner *.snap
	rm -rf parts stage prime .snapcraft
