# Names for the common tasks. Each target runs one script from scripts/ or one Go command; the
# scripts hold the logic and also run without make. `make` alone lists the targets.

.DEFAULT_GOAL := help
.PHONY: help ollama corpus check run eval pg schema kind-up kind-image kind-deploy kind-forward kind-down

help: ## list the targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN { FS = ":.*## " } { printf "  %-13s %s\n", $$1, $$2 }'

ollama: ## install Ollama and pull the two models (the server runs in its own terminal)
	bash scripts/setup-ollama.sh

corpus: ## fetch the Kubebuilder book sources into corpus/kubebuilder
	bash scripts/fetch-corpus.sh

check: ## gofmt, go vet and go test -race; all three must be clean
	@files="$$(gofmt -l cmd internal)"; if [ -n "$$files" ]; then echo "gofmt would change:"; echo "$$files"; exit 1; fi
	go vet ./...
	go test -race ./...

run: ## the service on 127.0.0.1:8080 with the in-memory index
	go run ./cmd/tutor

eval: ## the four eval runs one after the other, reports in .cache/eval-runs/
	bash scripts/run-eval.sh

pg: ## PostgreSQL with pgvector in Podman on 127.0.0.1:5432, passwords in .env
	bash scripts/setup-postgres.sh

schema: ## build the tutor database from db/ (scripts/apply-schema.sh --reset rebuilds it)
	bash scripts/apply-schema.sh

kind-up: ## create the Kind cluster when it is missing
	bash scripts/kind.sh up

kind-image: ## build the image and load it into the cluster (kind-deploy does this too)
	bash scripts/kind.sh image

kind-deploy: ## kind-up and kind-image, then apply deploy/ in one go and wait until it runs
	bash scripts/kind.sh deploy

kind-forward: ## port-forwards to the tutor (8081), Dex (5556) and Grafana (3000), restarted when a pod is replaced; Ctrl-C stops all three
	bash scripts/kind.sh forward

kind-down: ## delete the cluster with its database and passwords
	bash scripts/kind.sh down
