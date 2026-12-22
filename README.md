# Microblog

Microblog is a self-hosted blog for one writer. Publish short notes and longer Markdown posts from the same browser editor. Readers see the full text of each note and a short description of each article in one chronological feed.

The standalone server runs as a single Go executable. SQLite stores your writing, settings, and search index. Images live beside the database in your data directory.

<p>
  <img src="docs/desktop.png" width="71%" alt="Field Notes on desktop in light mode, with notes and an article in the same feed">
  <img src="docs/mobile.png" width="25%" alt="The same fictional blog on a phone in dark mode">
</p>

## Features

- **Writing** — Autosave drafts, preview Markdown, add images and link cards, and backdate entries.
- **Reading** — Browse notes and posts separately, search the full text, or explore tags and monthly archives.
- **Customization** — Set your wordmark, fonts, colors, footer links, and custom CSS. Readers can switch between light and dark themes.
- **Distribution** — Offer RSS and JSON Feed subscriptions, a read API, and optional delivery through Buffer or a webhook.
- **Portability** — Back up the whole site or export your writing as Markdown and JSON with your media files.

[First run](#first-run) · [Docker Compose](#docker-compose-optional) · [Maintenance](#maintenance) · [Build and test](#build-and-test) · [Contributing](https://github.com/secondrealm/microblog/blob/main/CONTRIBUTING.md) · [Security reports](SECURITY.md)

## First run

To build from source, install Go 1.27.5 or later and run these commands from the repository root. If you already have an extracted Linux binary, skip the build command.

```sh
go build -o microblog .
./microblog
```

1. Open [first-time setup](http://localhost:8080/admin/setup).
2. In a second terminal, run `cat data/setup-token` from the same directory. Enter the token and choose a password of at least 12 characters.
3. Go to [Writing](http://localhost:8080/admin) and choose **New note** or **New post**. Publish your entry and visit [your blog](http://localhost:8080/blog).
4. In **Settings**, customize the site name, bio, logo, favicon, and footer links.

The setup token expires after 30 minutes. Restart an uninitialized server to generate a new one. Setup closes after you create your password. Press Control-C to stop the server. Restarting signs you out.

For a persistent service, run as a dedicated user with a private writable data directory on local persistent storage. Use a single process per directory. All commands accept the data flag **before** the command name.

```sh
chmod +x microblog
./microblog -data /srv/microblog/data serve
```

### Configuration and HTTPS

Optional data/config.json example, read at startup

```json
{"Bind":"127.0.0.1:8080","Base":"https://blog.example.org"}
```

MICROBLOG_BIND and MICROBLOG_BASE override this file. A configured base takes precedence over the admin setting. Use an origin without a path. If starting on another port, set both. Default settings are localhost:8080, UTC, system appearance, Roboto, 420 visible graphemes and batches of 20.

Put an HTTPS proxy in front before allowing remote access. Example Caddyfile for a domain pointing at the server

```
blog.example.org {
    reverse_proxy 127.0.0.1:8080
}
```

Set Base to https://blog.example.org before starting. Session cookies use Secure with an HTTPS base. Forwarded headers are ignored. The login limit is six attempts per five minutes per connecting IP, shared across clients of one proxy. Restrict direct access to the backend port. GET /health checks the database. Keep the data directory outside the web root. Use private file permissions. Do not serve the uploads directory separately.

### Administration

- Notes and posts automatically preview the first eligible public web link in the body or, if none, the description. While you compose a draft, the server can request the linked URL including its query string and fetch a thumbnail. Avoid pasting private access links. Choose **Remove preview** to keep just the link or **Undo** to bring the card back. Removing a card cannot undo an earlier request. Published cards and thumbnails are served locally. A missing preview does not block publication.
- Published entries share a permanent sequence starting at /1. Notes use /n/number and posts use /p/slug. Every entry opens directly at /number. Posts also accept /p/number and the previous /slug links without redirects. Drafts receive a number on first publication. Deleted numbers stay retired.
- Notes display their body. Posts require a title, social description and body. The feed shows only the description. Search matches the title, description, Markdown and tags.
- Draft autosave runs after typing stops. Wait for Draft saved before leaving. Save draft, Preview, Publish and Update are distinct actions. Unpublish hides the published version and discards unsaved editor changes. Deleting removes the entry and its local delivery history.
- **Publication date** works for notes and posts. Leave it blank to publish now or choose a past day. Drafts remember the selection. Past dates use noon in the blog’s configured time zone. Future dates are unavailable. Editing the date reorders the entry in feeds and archives without changing its URL or sending another delivery. Leaving an existing date unchanged preserves the original timestamp.
- Add a JPEG or PNG in the editor or Media. Files are decoded and re-encoded, with a 10 MiB input and 20 megapixel limit. Uploaded images become publicly accessible when their /media/ path occurs in a published body or they are selected as the wordmark or favicon. Remove those references before deleting a file. A public image can be saved by others.
- Use comma-separated tags. Manage tags on Writing can rename, merge or remove a label throughout the site. Tags and slugs normalize to lowercase ASCII. An empty slug gets a fallback ID.
- Settings controls branding, navigation, color, font, custom CSS, feed length and syndication. Link destinations accept site-root paths, HTTP(S) and mailto addresses. The RSS switch hides the header shortcut. Feed discovery and feed URLs remain available.
- Browser Back and Return to feed restore the selected entry, position and expansion state with up to 25 batches and 500 expanded items. Without JavaScript, full previews, standard permalinks and Load more links work. Browser-local preferences control the theme.

### Feeds and read API

Use /feed.xml, /notes/feed.xml, /posts/feed.xml and /feed.json for the latest 50 entries. /archive groups entries by month. /tags/example, /search?q=example, /sitemap.xml and /robots.txt use the same public origin.

GET /api/v1/entries accepts optional type=note or type=post, tag, q and cursor. The response has entries and next_cursor. Send the opaque cursor with the same filters until empty. Each entry has id, type, url, published, tags, html and preview. For posts, html is the description. The detail URL contains the article.

## Optional external delivery

Disabled by default. Do not store tokens in the URL, the repository, admin text fields or exports. Supply BUFFER_TOKEN and/or WEBHOOK_SECRET in the service environment using your host's protected secret storage. Restart after changing environment variables.

1. Connect channels in Buffer. Use the [Buffer API](https://developers.buffer.com/guides/introduction.html) to obtain channel IDs for X and Substack Notes. Enter only the corresponding channel IDs in Settings. The [createPost mutation](https://developers.buffer.com/examples/create-text-post.html) requests automatic delivery with shareNow. Supported destinations depend on the Buffer account. A sent Buffer status means that Buffer returned a post ID.
2. Optionally enter a trusted HTTPS webhook URL. Payloads contain event_id, url, type and text. Verify the X-Microblog-Signature header against sha256= followed by the hex HMAC-SHA256 of the exact request bytes using WEBHOOK_SECRET. Deduplicate by event_id, also sent as Idempotency-Key. Respond with a 2xx status on acceptance.
3. In the editor, expand Syndication and explicitly choose destinations for first publication. Override social copy if needed. Posts include the canonical link. Long notes use an excerpt plus link. The [Buffer channel limits](https://support.buffer.com/articles/character-limits-for-each-social-network-mNDqsEV9Nf) are separate from the display threshold. The app uses the standard 280 weighted units for X and 10,000 characters for Substack Notes. The X estimator handles common emoji and HTTP(S) links. Provider validation is authoritative for unusual Unicode or URL syntax.
4. Check Settings for recent deliveries. Missing credentials or changed destinations fail closed. Rate limits and webhook server errors retry with backoff for up to five attempts. A timeout, interrupted send or uncertain Buffer response requires review. Check the destination before manually retrying. Edits and republication do not enqueue a second send. Unpublishing cancels pending jobs. It cannot retract external copies or interrupt a send already underway.

## Maintenance

Stop the process first. An exclusive lock prevents concurrent maintenance. Use a fresh destination outside the source tree for each operation.

```sh
./microblog -data data backup ../blog-backup-01
./microblog -data data export ../blog-export-01
./microblog -data ../restored-blog restore ../blog-backup-01
./microblog -data ../restored-blog serve
```

Backup copies the stopped database, any outstanding WAL, config and media. It includes the password hash, drafts and delivery state. Encrypt and restrict access to backups. Keep environment secrets separately in a password manager. Restore into a new directory and inspect the site without external credentials first. Review outstanding jobs against the destination before re-enabling delivery. A historical backup can contain pending jobs already delivered since the snapshot.

For full-fidelity import on a new host, use restore. Export is for independent reading and migration to another tool. It contains one Markdown file per entry, media/ and entries.json with Markdown, kind, slug, tags, status, social fields and UTC timestamps in Unix microseconds. Match each JSON entry to Kind-Slug.md. Export includes drafts and excludes account credentials and site configuration.

To change a known password, open **Settings → Change password**. Enter your current password, enter the new password twice and select **Update password**. Other sessions will be signed out.

To recover a forgotten password, stop the service and supply the new value on standard input. In Bash

```bash
read -r -s -p "New password: " password
printf '%s' "$password" | ./microblog -data data password
unset password
```

For upgrades, stop, take a backup, retain the old binary and replace it with the new build. On startup Goose applies embedded migrations. Existing versioned databases receive a sibling .before-TIMESTAMP backup before schema upgrades. Check /health, the site, a permalink, media and login. For rollback, stop and use the previous binary with a fresh restore of its matching backup. Keep the upgraded data until rollback checks pass.

## Docker Compose (optional)

With a recent Docker Compose installation in the source directory

```sh
docker compose up --build -d
docker compose cp microblog:/data/site/setup-token ./setup-token
cat ./setup-token
```

Remove the temporary local token copy after setup. The image runs as UID 10001. The named volume is mounted at /data. Only the host loopback port is published. Set MICROBLOG_BASE for your public origin. Docker Compose down preserves the volume unless you request volume deletion. For a stopped backup, use docker compose stop followed by docker compose cp microblog:/data/site ./site-backup with a new destination. Protect that copy. Multi-architecture builds use BuildKit TARGETARCH.

## Build and test

Use the Go toolchain specified in go.mod. The browser tests also require Node.js 24 and npm.

```sh
gofmt -l *.go
go vet ./...
go test ./...
go test -race ./...
go build -o microblog .
npm ci
# Linux only, or configure Chrome locally on macOS
npx playwright install --with-deps chromium
npm test
./scripts/package.sh
```

The browser suite runs a copy of the binary in a new temporary directory, uses Chrome on macOS and Chromium on Linux, and prints the directory containing test screenshots. No API keys are required. The standalone server runs without Node.js. The GitHub Actions workflow tests, builds and archives Linux amd64 and arm64 binaries without publishing a release.

See [LICENSE](LICENSE) for the MIT application license and [NOTICE](NOTICE) for design and asset credits. The `licenses/` directory contains third-party license terms.

## Vercel hosting

For optional serverless hosting, import the repository into a new Vercel project and connect a dedicated private Blob store. Set `BLOB_READ_WRITE_TOKEN` for that store and generate at least 32 random characters for `MICROBLOG_SETUP_TOKEN`. Visit /admin/setup once to set a password. The setup endpoint
closes after initialization. Preview deployments reject dynamic requests.

Each request uses a fresh temporary directory. The function reads the SQLite
database and uploads together and saves changes with a conditional write.
Reload before retrying a concurrent edit. This design suits a small site because
each dynamic request reads the entire snapshot. Keep uploads small enough for
Vercel request and response limits. The local data directory is independent.
The hosted handler does not run the background delivery worker. Use the
standalone server for Buffer or webhook delivery.
