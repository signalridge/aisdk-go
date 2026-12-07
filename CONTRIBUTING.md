# Contributing to aisdk-go

Thanks for contributing to aisdk-go. Keep pull requests focused, preserve the zero-dependency standard-library design (`CGO_ENABLED=0`), and keep implementation, tests, and documentation aligned.

## Development setup

aisdk-go requires the Go version declared in `go.mod` (`go 1.26`) and has zero external runtime dependencies.

### Go version support policy

Following `golang.org/x` conventions, `aisdk-go` supports the two most recent Go major releases:

- The `go` directive in `go.mod` is set to the **oldest Go release still supported** by the Go team (currently `go 1.26`, while the supported releases are Go 1.26 and Go 1.27).
- CI runs the full check, race, and UI-stream conformance suite against both `1.26.x` and `1.27.x`.
- When a new Go major release ships, the minimum `go` directive in `go.mod` is bumped to the new oldest supported Go release and the CI matrix is updated accordingly.

```bash
git clone https://github.com/signalridge/aisdk-go.git
cd aisdk-go
make check
```

## Before opening a pull request

Run formatting, vet, cross-platform checks, and race tests:

```bash
make check       # gofmt, CGO_ENABLED=0 vet, CGO_ENABLED=0 test
make test-race   # go test -race -cover ./...
make vet-cross   # CGO_ENABLED=0 go vet across darwin/linux/windows x amd64/arm64
```

## Commits and pull requests

Use [Conventional Commits](https://www.conventionalcommits.org/) for commits and pull request titles. CI runs an advisory check on PR titles; Release Please uses commits and PR titles on `main` to generate `CHANGELOG.md` entries and propose version bumps:

- `feat`
- `fix`
- `perf`
- `refactor`
- `deps`
- `security`
- `revert`
- `docs`
- `style`
- `chore`
- `test`
- `ci`
- `build`

Accepted forms are `<type>: <description>` and `<type>(<scope>): <description>`, for example `feat(openai): add reasoning effort option` or `fix(stream): handle empty SSE event`. Mark breaking changes with `!` (for example `feat!: change LanguageModel signature`) and include a `BREAKING CHANGE:` footer in the commit or PR body when details are needed.

## Release automation and Go module versioning

Release Please owns `CHANGELOG.md`, `.release-please-manifest.json`, the release pull request (`chore: release <version>`), and `v*` release tags. Do not hand-edit release versions or manually create/push release tags during ordinary work.

Because Go module consumers, `go.sum`, and module proxies treat published version tags as immutable:

- **Never move or delete a published tag.** Once a `v*` tag is pushed, leave it untouched.
- **Use `retract` in `go.mod` for bad versions.** If a published version has a critical flaw or was released by mistake, publish a subsequent patch release that adds a `retract` directive in `go.mod` (for example `retract v1.2.3 // broken release`) instead of moving or deleting the tag.
- **Major versions `v2+` require a `/v2` module path.** Per Go module major-version semantics, breaking public API changes after `v1.0.0` require incrementing the module path suffix in `go.mod` (`module github.com/signalridge/aisdk-go/v2`, `/v3`, etc.) and updating internal package imports accordingly.

Pull request CI runs `golang.org/x/exp/cmd/gorelease` against the latest release tag: incompatible API changes produce a warning while the module is on `v0.x` and fail CI once the major version is `>= 1`. Tag-triggered Release CI verifies `go vet ./...`, `go test ./...`, and clean-module `go list -m` / `go mod download` resolution at the published tag.

## License

Contributions are dual-licensed under `MIT OR Apache-2.0`. See [LICENSE-MIT](LICENSE-MIT) and [LICENSE-APACHE](LICENSE-APACHE).
