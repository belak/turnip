# Turnip task runner.

# Show the list of recipes
default:
    @just --list

# Build the turnip binary into tmp/
[group('build')]
build: generate
    mkdir -p tmp
    CGO_ENABLED=0 go build -o tmp/turnip ./cmd/turnip

# Generate code (go generate)
[group('build')]
generate:
    go generate ./...

# Remove build artifacts
[group('build')]
clean:
    rm -rf tmp/

# Run all tests
[group('check')]
test: generate
    CGO_ENABLED=0 go test ./...

# Rewrite golden files from the current output; review the diff
[group('check')]
golden:
    CGO_ENABLED=0 go test ./internal/paths ./internal/intent ./internal/review ./internal/tag ./internal/rename ./internal/gain ./internal/art ./internal/fix ./internal/mirror ./internal/recompress -update

# Run linting checks
[group('check')]
lint:
    golangci-lint run

# Format all code (pass --fail-on-change to check only)
[group('check')]
fmt *args:
    treefmt {{ args }}

# Run CI's checks before committing: regenerate, then formatting, lint, and
# tests. Commit anything it regenerates; CI fails on uncommitted output.
[group('check')]
check: generate (fmt "--ci") lint test

# Verify that generated files are up to date and committed
[group('ci')]
check-generate: generate
    @test -z "$(git status --porcelain)" || (echo "uncommitted generated changes:" && git status --short && exit 1)

# Run turnip from source (just run doctor)
[group('dev')]
run *args:
    go run ./cmd/turnip {{ args }}
