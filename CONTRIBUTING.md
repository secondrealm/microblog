# Contributing to Microblog

Microblog is a self-hosted blog for one writer. Contributions that make writing, reading, and running a blog easier are welcome. A clear bug report, a corrected setup step, or a small regression test is a good first contribution.

## Report a problem or suggest a change

**For suspected security issues, follow the [private reporting instructions](SECURITY.md).** Keep sensitive details out of public issues and pull requests.

Search [existing issues](https://github.com/secondrealm/microblog/issues) before opening a new one.

- **Bugs** — Describe what you expected and what happened. Include the version or commit, how you run Microblog, and the shortest steps that reproduce the problem. For display issues, mention your browser and screen size.
- **Features** — Describe the task you want to accomplish and what gets in the way. For larger changes, especially to storage, publishing, or hosting, consider discussing the idea before building it.
- **Documentation** — Small fixes can go straight to a pull request. Include the command or page you checked.

Use fictional entries in examples and screenshots. Leave out credentials, setup tokens, private links, drafts, and database files.

## Run a development blog

Fork the repository, clone your fork, and create a branch from `main`. From the repository root, use the Go version in [go.mod](go.mod) to start a disposable blog.

```sh
go build -o microblog .
./microblog -data data/dev serve
```

Open [first-time setup](http://localhost:8080/admin/setup). In another terminal at the repository root, run `cat data/dev/setup-token` and enter the token in the browser. Use a fresh data directory for development because the server applies database migrations on startup.

Go embeds [templates](templates/), [static assets](static/), and [migrations](migrations/) in the executable. After editing them, stop the server, rebuild, and restart it with the same data directory.

## Test your change

Choose checks that cover the behavior you changed. For documentation changes, check the links and try any commands you edited.

### Go

Format the Go files you changed with `gofmt -w`. Run these checks from the repository root.

```sh
gofmt -l *.go
go vet ./...
go test ./...
go test -race ./...
```

The formatting check should print no filenames. For a bug fix, add a test that reproduces the original failure. To run one test while iterating, try `go test -run '^TestSharedPermalinks$' .`.

For schema changes, add a new numbered SQL migration. Keep released migrations intact and test both a fresh database and an upgrade. See `TestUpgradeAndTags` in [main_test.go](main_test.go).

### Browser

For editor or reader changes, use Node.js 24 and npm. The [Playwright suite](tests/browser.mjs) copies the compiled executable into a temporary directory, so rebuild before running it.

```sh
go build -o microblog .
npm ci
# Linux only. On macOS, install Google Chrome instead.
npx playwright install --with-deps chromium
npm test
```

For visual changes, check narrow and wide screens in light and dark mode. For changes to publishing or visibility, check both the signed-in editor and a signed-out reader.

## Open a pull request

Target `main` and keep the change focused on one problem. Explain what changed, link any related issue, and list the checks you ran or could not run. For visible changes, include before-and-after screenshots when helpful. Call out any upgrade steps, configuration changes, or effects on existing post URLs and feeds.

Review the diff for local data and generated files before pushing. The [GitHub Actions workflow](.github/workflows/build.yml) also checks Docker persistence and builds Linux packages for AMD64 and ARM64.
