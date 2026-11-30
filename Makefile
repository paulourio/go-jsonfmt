# go-jsonfmt build/test loop. Everything is pure Go (CGO_ENABLED=0) and the
# package needs a 64-bit platform.
#
# Two builds matter: the default build uses the portable SWAR scanner, and
# GOEXPERIMENT=simd enables the archsimd kernels (AVX2 on amd64, NEON on
# arm64). Every check runs on both, and lint also type-checks arm64. A third,
# GOEXPERIMENT=simd,nojsonv2, swaps encoding/json back to the classic v1
# scanner (jsonv2 is on by default since Go 1.27): tests then check
# acceptance against classic json.Valid, and compare_v1_test.go compiles.

export CGO_ENABLED := 0
SIMD      := GOEXPERIMENT=simd
SIMDV1    := GOEXPERIMENT=simd,nojsonv2
FUZZTIME  ?= 60s
# Benchmarks pin to an idle physical core picked by scripts/idlecpu.sh; set
# BENCH_CPU to choose one yourself.
BENCH_CPU ?=
PAR       ?= 5

.PHONY: all check test race lint test-build kernel-asm fuzz bench compare compare-parallel corpus build clean

all: check build

check: lint test test-build kernel-asm

test:
	go test ./...
	$(SIMD) go test ./...
	$(SIMDV1) go test ./...

# The race detector needs cgo; only this test target enables it.
race:
	CGO_ENABLED=1 $(SIMD) go test -race ./...

lint:
	golangci-lint run ./...
	$(SIMD) golangci-lint run ./...
	GOARCH=arm64 golangci-lint run ./...
	$(SIMD) GOARCH=arm64 golangci-lint run ./...
	$(SIMDV1) golangci-lint run ./...

# Link every package's test binary for arm64 (linux and darwin) in both
# builds: lint type-checks arm64 code but never links it.
PKGS := . ./internal/scan ./cmd/jsonfmt
test-build:
	for os in linux darwin; do for pkg in $(PKGS); do \
		GOOS=$$os GOARCH=arm64 go test -c -o /dev/null $$pkg && \
		$(SIMD) GOOS=$$os GOARCH=arm64 go test -c -o /dev/null $$pkg || exit 1; \
	done; done

# Guard the SIMD kernels' machine code. AVX2, at both GOAMD64 levels that
# ship (v1 for tests, v3 for releases and benchmarks): no legacy-SSE
# (non-VEX) instruction on a vector register, which stalls on dirty upper
# YMM halves (a composite-literal store compiled to MOVUPS once made the
# kernel slower than SWAR), and a VZEROUPPER before returning. GNU objdump
# reads the amd64 code, because go tool objdump cannot decode VEX ANDN (at
# v3) and loses sync after it. NEON: no calls except the runtime's stack and
# bounds checks.
AVX2_SYM := github.com/paulourio/go-jsonfmt/internal/scan.classifyAVX2
kernel-asm:
	mkdir -p dist
	for v in v1 v3; do \
		asm=dist/kernel-amd64-$$v.asm; \
		$(SIMD) GOAMD64=$$v go test -c -o dist/kernel-amd64-$$v.test ./internal/scan || exit 1; \
		objdump -d --no-show-raw-insn --disassemble='$(AVX2_SYM)' dist/kernel-amd64-$$v.test > $$asm || exit 1; \
		grep -q vzeroupper $$asm || { echo "classifyAVX2 ($$v) lacks VZEROUPPER"; exit 1; }; \
		! grep -q '(bad)' $$asm || { echo "objdump could not decode classifyAVX2 ($$v)"; exit 1; }; \
		legacy=$$(awk -F'\t' 'NF >= 2 && $$2 ~ /%[xy]mm/ { split($$2, w, " "); if (w[1] !~ /^v/) print }' $$asm); \
		[ -z "$$legacy" ] || { echo "legacy-SSE instruction in classifyAVX2 ($$v):"; echo "$$legacy"; exit 1; }; \
	done
	$(SIMD) GOARCH=arm64 go test -c -o dist/kernel-arm64.test ./internal/scan
	go tool objdump -s 'scan\.classifyNEON$$' dist/kernel-arm64.test > dist/kernel-arm64.asm
	@! grep CALL dist/kernel-arm64.asm | grep -vE 'runtime\.(morestack_noctxt|panicBounds)' || \
		{ echo "classifyNEON calls a function"; exit 1; }

# Every fuzz target, one after another (go test fuzzes one target per run).
# Minimizing each new interesting input defaults to 60 s, during which no
# fuzzing happens; on large inputs that stalled runs, so it is capped.
FUZZMIN ?= 5s
FUZZ_ROOT := FuzzFormat FuzzFormatOptions FuzzSyntaxError
FUZZ_SCAN := FuzzKernels FuzzScanner
fuzz:
	for f in $(FUZZ_ROOT); do $(SIMD) go test -run '^$$' -fuzz "^$$f\$$" -fuzztime $(FUZZTIME) -fuzzminimizetime $(FUZZMIN) . || exit 1; done
	for f in $(FUZZ_SCAN); do $(SIMD) go test -run '^$$' -fuzz "^$$f\$$" -fuzztime $(FUZZTIME) -fuzzminimizetime $(FUZZMIN) ./internal/scan || exit 1; done

# Benchmarks write raw results (text) under docs/results, the only source of
# the generated reports; each report is written to a temporary file and
# moved into place only when generation succeeds.
bench:
	scripts/bench.sh docs/results/benchmarks $(BENCH_CPU)
	scripts/benchreport.sh docs/results/benchmarks > docs/benchmarks.md.tmp
	mv docs/benchmarks.md.tmp docs/benchmarks.md

# Pinned 1 MiB comparison against encoding/json v1 and v2 and between our
# kernels.
compare:
	scripts/compare.sh docs/results/compare $(BENCH_CPU)
	scripts/comparereport.sh docs/results/compare > docs/compare.md.tmp
	mv docs/compare.md.tmp docs/compare.md

# The same comparison sharded across PAR idle physical cores: about PAR times
# faster, with lower absolute numbers, so it has its own report.
compare-parallel:
	scripts/compare-parallel.sh docs/results/compare-parallel $(PAR)
	scripts/comparereport.sh docs/results/compare-parallel > docs/compare-parallel.md.tmp
	mv docs/compare-parallel.md.tmp docs/compare-parallel.md

# Download the classic simdjson benchmark documents into testdata/corpus
# (git-ignored), pinned by commit and verified by SHA-256. Benchmarks pick
# them up automatically.
SIMDJSON_REV := 6584ccc9c7e3187fc2ceb313199311e5a944b6d2
corpus:
	mkdir -p testdata/corpus
	cd testdata/corpus && sha256sum -c ../corpus.sha256 2>/dev/null || { \
		for f in twitter citm_catalog; do \
			curl -fsSL --proto '=https' --tlsv1.2 -o $$f.json \
				https://raw.githubusercontent.com/simdjson/simdjson/$(SIMDJSON_REV)/jsonexamples/$$f.json || exit 1; \
		done; \
		sha256sum -c ../corpus.sha256; }

# Release builds target x86-64-v3 (TZCNT, BMI, POPCNT without runtime checks),
# which every deployment target supports; tests run at the default v1.
build:
	$(SIMD) GOAMD64=v3 go build -trimpath -ldflags '-s -w' -o dist/ ./cmd/jsonfmt

clean:
	rm -rf dist
