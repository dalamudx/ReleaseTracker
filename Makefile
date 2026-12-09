.PHONY: help install dev run-backend run-frontend lint test test-backend test-frontend format clean build dbmate-migrate version

# Default target
.DEFAULT_GOAL := help

# Variable definitions
GO = go
PYTHON = python3
UV = uv
NPM = npm
DATA_DIR ?= $(CURDIR)/backend/data
MIGRATIONS_DIR ?= $(CURDIR)/backend/dbmate/migrations

help: ## Show help information
	@echo "Usage: make [target]"
	@echo ""
	@echo "Available targets:"
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

install: ## Install all dependencies (Go backend and frontend)
	@echo "📦 Installing Go backend dependencies..."
	cd backend-go && $(GO) mod download
	@echo "📦 Installing frontend dependencies..."
	cd frontend && $(NPM) ci

run-backend: ## Migrate and run the Go backend service
	@echo "🚀 Starting Go backend service..."
	cd backend-go && RELEASETRACKER_DATA_DIR="$(DATA_DIR)" DBMATE_MIGRATIONS_DIR="$(MIGRATIONS_DIR)" RELEASETRACKER_SERVER_MODE=full RELEASETRACKER_LISTEN_ADDR=0.0.0.0:8000 $(GO) run -mod=readonly ./cmd/releasetracker migrate-and-serve

run-frontend: ## Wait for backend readiness, then run the frontend service
	@echo "🚀 Starting frontend service..."
	cd frontend && $(NPM) run dev

dev: ## Run both services; start the frontend only after the backend is ready
	@echo "🚀 Starting the development environment..."
	@$(MAKE) -j2 run-backend run-frontend

lint: ## Check code (Go vet, frontend eslint)
	@echo "🔍 Checking Go backend code..."
	cd backend-go && $(GO) vet -mod=readonly ./...
	@echo "🔍 Checking frontend code..."
	cd frontend && $(NPM) run lint

test: test-backend test-frontend ## Run backend and frontend unit tests

test-backend: ## Run Go backend race test suite
	cd backend-go && $(GO) test -mod=readonly -race -count=1 ./...

test-frontend: ## Run frontend unit tests
	cd frontend && $(NPM) run test

format: ## Format Go backend code
	@echo "✨ Formatting Go backend code..."
	cd backend-go && gofmt -w .

build: ## Build the frontend production bundle
	@echo "🏗️ Building frontend..."
	cd frontend && $(NPM) run build

version: ## Synchronize the version number. Usage: make version VERSION=1.0.1
	@test -n "$(VERSION)" || (echo "VERSION is required, for example: make version VERSION=1.0.1" && exit 1)
	UV=$(UV) $(PYTHON) scripts/sync_version.py $(VERSION)

dbmate-migrate: ## Run dbmate migrations against the current releases.db
	@echo "🛫 Running dbmate migrations..."
	cd backend-go && RELEASETRACKER_DATA_DIR="$(DATA_DIR)" DBMATE_MIGRATIONS_DIR="$(MIGRATIONS_DIR)" $(GO) run -mod=readonly ./cmd/releasetracker migrate

clean: ## Clean build artifacts and caches
	@echo "🧹 Cleaning build artifacts and caches..."
	find . -type d -name "__pycache__" -exec rm -rf {} +
	find . -type d -name ".pytest_cache" -exec rm -rf {} +
	find . -type d -name ".ruff_cache" -exec rm -rf {} +
	find . -type f -name "*.pyc" -delete
	rm -rf frontend/dist
