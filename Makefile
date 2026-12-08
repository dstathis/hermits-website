IMAGE := dstathis/hermits-website
TAG   := latest

.PHONY: help test test-unit image push run stop logs clean lint vet deploy seed purge-pending

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

test: ## Run full test suite (requires Docker)
	./scripts/test.sh

test-unit: ## Run unit tests only (database-backed tests report as SKIP)
	go test -v ./...

lint: ## Run go vet
	go vet ./...

image: ## Build Docker image
	docker build -t $(IMAGE):$(TAG) .

push: image ## Build and push image to Docker Hub
	docker push $(IMAGE):$(TAG)

run: ## Start all services with docker compose
	docker compose up -d

deploy: ## Pull latest image and restart services
	docker compose pull
	docker compose up -d

stop: ## Stop all services
	docker compose down

logs: ## Tail service logs
	docker compose logs -f

clean: ## Stop services and remove volumes
	docker compose down -v

seed: ## Create an admin user (usage: make seed USER=admin PASS=changeme EMAIL=admin@example.com)
	docker compose exec app ./seed $(USER) $(PASS) $(EMAIL)

purge-pending: ## Delete every never-confirmed subscriber (irreversible; prints the row count)
	docker compose exec -T db psql -U hermits -d hermits \
		-c "DELETE FROM subscribers WHERE confirmed = false;"
# confirmed = false means exactly one thing: signed up, never clicked the
# confirmation link. Unsubscribing deletes the row outright, so this no longer
# sweeps up people who left on purpose. See "Unsubscribing" in the README.
