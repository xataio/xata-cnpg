SHELL := /bin/bash

CHART_NAME := cloudnative-pg
GITHUB_REPOSITORY ?= xataio/xata-cnpg
# OCI repository names must be lowercase. GitHub keeps the owner's case (`ClickHouse`).
CHART_REGISTRY ?= oci://ghcr.io/$(shell echo '$(GITHUB_REPOSITORY)' | tr '[:upper:]' '[:lower:]')/charts

GIT_COMMIT_FULL := $(shell git rev-parse HEAD)
GIT_COMMIT_SHORT := g$(shell printf '%.7s' $(GIT_COMMIT_FULL))

# VERSION can be overridden from CI: make push-charts VERSION=g1234567
VERSION ?= $(GIT_COMMIT_SHORT)

env: # Print Makefile variables for debugging
	@echo "CHART_NAME: $(CHART_NAME)"
	@echo "CHART_REGISTRY: $(CHART_REGISTRY)"
	@echo "GIT_COMMIT_FULL: $(GIT_COMMIT_FULL)"
	@echo "GIT_COMMIT_SHORT: $(GIT_COMMIT_SHORT)"

version: # Print the chart version for the current commit
	@echo "0.0.0-$(VERSION)"

registry: # Print the chart registry/repo
	@echo "$(CHART_REGISTRY)"

# Update CRDs from operator source.
# Wraps output with Helm conditional so users can skip CRD installation via values.yaml (crds.create: false).
# This matches upstream's release process: https://github.com/cloudnative-pg/charts/blob/main/RELEASE.md
update-crds:
	@echo "Updating CRDs from config/helm"
	@echo '{{- if .Values.crds.create }}' > $(CHART_NAME)/templates/crds/crds.yaml
	@kustomize build ../config/helm >> $(CHART_NAME)/templates/crds/crds.yaml
	@echo '{{- end }}' >> $(CHART_NAME)/templates/crds/crds.yaml

# Inject image tag into chart values.yaml
# Usage: make inject-tags IMAGE=ghcr.io/xataio/xata-cnpg/cloudnative-pg TAG=g1234567
inject-tags:
	@echo "Injecting image $(IMAGE):$(TAG) into $(CHART_NAME)/values.yaml"
	yq eval '.image.repository = "$(IMAGE)"' -i $(CHART_NAME)/values.yaml
	yq eval '.image.tag = "$(TAG)"' -i $(CHART_NAME)/values.yaml

# Version the chart with git commit
version-chart:
	@echo "Setting $(CHART_NAME) version to 0.0.0-$(VERSION)"
	yq eval '.version = "0.0.0-$(VERSION)" | .appVersion = "$(VERSION)"' -i $(CHART_NAME)/Chart.yaml

# Package and push chart
push-chart: version-chart
	@set -e; \
	echo "Packaging $(CHART_NAME)"; \
	helm package $(CHART_NAME); \
	echo "Pushing $(CHART_NAME) to $(CHART_REGISTRY)"; \
	helm push $(CHART_NAME)-0.0.0-$(VERSION).tgz $(CHART_REGISTRY); \
	rm -f $(CHART_NAME)-0.0.0-$(VERSION).tgz

# Push chart (run `make update-crds` locally if CRDs changed)
push-charts: push-chart

lint:
	helm lint $(CHART_NAME)

template:
	helm template $(CHART_NAME) $(CHART_NAME)
