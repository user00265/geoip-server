# GeoIP Server

GeoIP Server is a local distribution point for MaxMind GeoIP databases, designed to avoid external service dependencies and authentication headaches. It downloads, updates, and serves both legacy (v1) and modern (v2) GeoIP databases over HTTP.

## Features
- Downloads and refreshes the v1 and v2 databases on a schedule
- Serves the databases over HTTP from the Go standard library (`net/http`)
- Conditional HTTP fetching and serving (If-Modified-Since, Last-Modified)
- Verifies the SHA-256 checksum MaxMind publishes for every v2 archive
- Publishes downloads atomically, so clients never receive a half-written database
- Exponential backoff with jitter on failure, and stops retrying rejected credentials
- Structured logging with log levels, colorized when attached to a terminal
- Graceful shutdown on SIGINT/SIGTERM
- Docker image built on a hardened, non-root base
- Healthcheck CLI and `/health` endpoint for container monitoring
- GitHub Actions for CI and Renovate for dependency updates

## Environment Variables
- `PORT`: HTTP server port (default: 7502)
- `LOGLEVEL`: Logging level — trace, debug, info, warn, error, fatal, panic (default: warn)
- `UPDATE_INTERVAL`: Seconds between refreshes (default: 86400)
- `DATABASE_DIR`: Directory holding the `v1/` and `v2/` database subdirectories (default: `db`)
- `GEOIPV1_URLS`: Comma-separated v1 database URLs
- `MAXMIND_ACCOUNT_ID`: MaxMind account ID (required for v2)
- `MAXMIND_LICENSE_KEY`: MaxMind license key (required for v2)

## Update behavior

Each database generation is updated by its own goroutine, which owns its entire
schedule. After a fully successful pass it sleeps for `UPDATE_INTERVAL`; a
conditional request makes an unchanged database cost a single 304 response.

When a download fails, only the failed databases are retried, on an exponential
backoff with jitter — 30s, 1m, 2m, and so on up to an hour between attempts.
Both providers serve every database from one host, so a tighter retry loop
would read as abuse.

Rejected credentials (HTTP 401 or 403) are treated differently from transient
failures. They back off much harder — starting at an hour — and after five
consecutive credential failures the v2 updater stops entirely and says so in the
log. Retrying is pointless: credentials come from the environment, so a
corrected license key only takes effect when the process restarts.

### Integrity

MaxMind publishes a SHA-256 digest alongside each v2 archive. Every download is
buffered and hashed before anything is extracted, and a mismatch is discarded
and retried rather than published.

The legacy v1 mirror (mailfud.org) publishes no checksums in any form — not on
its index and not in its own update script — so the CRC that gzip verifies while
decompressing is the only integrity check available for those files.

## Usage

### Build and Run Locally
```sh
git clone https://github.com/user00265/geoip-server.git
cd geoip-server
go build -o geoip-server .
./geoip-server
```

### Docker
```sh
docker build -t geoip-server .
docker run -e PORT=7502 -p 7502:7502 geoip-server
```

### Docker Compose
```sh
docker compose up --build
```

### Healthcheck
```sh
./geoip-server healthcheck
```

Probes `/health` on the configured port and exits non-zero when the server does
not answer.

### Development
```sh
go test ./...
golangci-lint run ./...
```

## HTTP Endpoints

The following endpoints are registered for fetching the GeoIP files obtained
by this daemon.

### GeoIP (v1)
 - `/GeoIP.dat`
 - `/GeoIPv6.dat`
 - `/GeoIPCity.dat`
 - `/GeoIPCityv6.dat`
 - `/GeoIPASNum.dat`
 - `/GeoIPASNumv6.dat`
 - `/GeoIPISP.dat`
 - `/GeoIPISPv6.dat`
 - `/GeoIPOrg.dat`
 - `/GeoIPOrgv6.dat`

### GeoIP (v2)
 - `/GeoLite2-ASN.mmdb`
 - `/GeoLite2-City.mmdb`
 - `/GeoLite2-Country.mmdb`

### Operations
 - `/health`

## MIT License

Copyright (c) 2025 Elisamuel Resto Donate

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
