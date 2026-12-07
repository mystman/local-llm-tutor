# The tutor and load binaries in one small image, for the Kind cluster
# (scripts/kind-deploy.sh builds it). No corpus, index or password goes into it:
# the load Jobs fetch the book themselves, and the passwords come from a
# Kubernetes Secret.

# Stage 1: compile. The Go version matches go.mod.
FROM docker.io/library/golang:1.27.4-trixie AS build
WORKDIR /src
# The modules first, so a code change does not download them again.
COPY go.mod go.sum ./
RUN go mod download
# Only the code is copied, so .env, the corpus and the index stay out of the layers.
COPY cmd/ cmd/
COPY internal/ internal/
# Without cgo the binaries are static and need no C library in the next stage.
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/tutor ./cmd/load

# Stage 2: run. Scratch is empty: no shell, no CA certificates, no time zones,
# no /etc/passwd. The binaries need none of them, because Ollama and PostgreSQL
# are reached without TLS. HTTPS later would need the CA file copied from the
# build stage.
FROM scratch
COPY --from=build /out/tutor /out/load /usr/local/bin/
# A numeric user needs no /etc/passwd, and Kubernetes' runAsNonRoot can check it.
USER 65532:65532
# The load Jobs set their own command.
ENTRYPOINT ["/usr/local/bin/tutor"]
