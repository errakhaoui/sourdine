# Sourdine — common commands. Run `make help`.

.PHONY: help deps test test-race eval quality live e2e-bt app pkg run demo clean

help:
	@echo "make deps     - download RNNoise weights (once)"
	@echo "make test     - unit tests"
	@echo "make eval     - quality report in eval-out/report.md"
	@echo "make quality  - quality gate tests (real RNNoise)"
	@echo "make live     - live test through BlackHole (needs mic permission)"
	@echo "make e2e-bt   - live end-to-end with a Bluetooth mic as clock (skips without one)"
	@echo "make app      - build build/Sourdine.app"
	@echo "make pkg      - installer dist/Sourdine-<v>.pkg (app + Sourdine mic)"
	@echo "make run      - build then open the app"
	@echo "make demo     - run the UI with fake audio (no mic needed)"

deps:
	bash scripts/fetch-model.sh

test: deps
	go vet ./...
	go test ./...

test-race: deps
	go test -race ./...

eval: deps
	go run ./cmd/sw-eval -out eval-out

quality: deps
	go test -tags quality ./...

live: deps
	go test -tags live -v ./internal/audio/
	bash scripts/test-quit.sh

e2e-bt: deps
	bash scripts/e2e-bluetooth.sh

app: deps
	bash packaging/build-app.sh

pkg: app
	bash packaging/build-pkg.sh

run: app
	open build/Sourdine.app

demo:
	go run -tags demo ./cmd/sourdine

clean:
	rm -rf build dist eval-out
