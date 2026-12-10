package files

const dockerIgnore = `.git/
.github/
build/
node_modules/
plugins/
storage/
uploads/
env.joss
env.enc
.env*
*.sqlite
*.sqlite-*
*.db
*.db-*
*.log
log.txt
**/*.pem
**/*.key
`

const dockerBuilder = `FROM debian:bookworm-slim AS builder

RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl unzip \\
    && rm -rf /var/lib/apt/lists/*

ARG JOSS_RELEASE=v3.6.8.6-beta.9
RUN set -eu; \\
    arch="$(dpkg --print-architecture)"; \\
    case "$arch" in amd64|arm64) ;; *) echo "Unsupported architecture: $arch" >&2; exit 1 ;; esac; \\
    release="https://github.com/joss-language/Joss-Programming-Language/releases/download/${JOSS_RELEASE}"; \\
    mkdir /tmp/joss-download; \\
    cd /tmp/joss-download; \\
    curl -fsSLO "$release/jossecurity-linux.zip"; \\
    curl -fsSLO "$release/SHA256SUMS.txt"; \\
    grep -E '^[[:xdigit:]]{64} [ *]jossecurity-linux[.]zip$' SHA256SUMS.txt > linux.sha256; \\
    sha256sum -c linux.sha256; \\
    unzip -p jossecurity-linux.zip "joss-linux-${arch}" > /usr/local/bin/joss; \\
    chmod 0755 /usr/local/bin/joss; \\
    cd /; \\
    rm -rf /tmp/joss-download

WORKDIR /app
COPY . .
RUN if [ -f joss.yaml ]; then joss pub install; fi \\
    && mkdir -p /out \\
    && joss build main.joss -o /out/main

`

const dockerRuntime = `
RUN if [ -n "$JOSS_RUNTIME_PACKAGES" ]; then \\
        apt-get update && apt-get install -y --no-install-recommends $JOSS_RUNTIME_PACKAGES \\
        && rm -rf /var/lib/apt/lists/*; \\
    fi \\
    && install -d -o 10001 -g 10001 /app/storage
WORKDIR /app
COPY --from=builder --chmod=0755 /out/main /app/main
USER 10001:10001
`

func getDockerfile(web bool) string {
	const runtimeBase = "FROM debian:bookworm-slim\n\n"
	if web {
		return dockerBuilder + runtimeBase + "ARG JOSS_RUNTIME_PACKAGES=\"libsqlite3-0 ca-certificates libssl3\"\n" + dockerRuntime + `ENV APP_ENV=production HOST=0.0.0.0 PORT=8080 DB=sqlite DB_PATH=/app/storage/database.sqlite
EXPOSE 8080
ENTRYPOINT ["/app/main"]
`
	}
	return dockerBuilder + runtimeBase + "ARG JOSS_RUNTIME_PACKAGES=\n" + dockerRuntime + `ENTRYPOINT ["/app/main"]
`
}
