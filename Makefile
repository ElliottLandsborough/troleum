IMAGE_NAME ?= troleum-app:local
CONTAINER_NAME ?= troleum_app
HOST_PORT ?= 8080
CONTAINER_PORT ?= 8080
LOCAL_ENV_FILE ?= .env
LOCAL_JSON_DIR ?= $(CURDIR)/json
LOCAL_TMPFS ?= /tmp:rw,noexec,nosuid,nodev,size=64m
LOCAL_EXTRA_RUN_ARGS ?=

# Memory cap for the container. In production (Dec 2026) the app uses
# about 20-30 MB, peaking at 31 MB (memory.peak, startup included), so this
# leaves about 3x headroom.
# --memory-swap equal to --memory stops the container using swap, so a
# runaway process is killed and restarted instead of pushing the host into
# heavy swapping. GOMEMLIMIT makes Go's GC work harder before the hard cap;
# it sits below the cap to leave room for memory Go does not manage.
MEMORY_LIMIT ?= 96m
GO_MEMORY_LIMIT ?= 72MiB
MEMORY_RUN_ARGS = --memory=$(MEMORY_LIMIT) --memory-swap=$(MEMORY_LIMIT) -e GOMEMLIMIT=$(GO_MEMORY_LIMIT)

REMOTE_IMAGE_NAME ?= troleum-app:runtime
REMOTE_IMAGE_TAR ?= troleum_runtime.tar
REMOTE_HOST ?= tango-delta-001-deploy
REMOTE_SSH_USER ?= deploy
REMOTE_CONN ?= $(REMOTE_SSH_USER)@$(REMOTE_HOST)
REMOTE_PLATFORM ?= linux/amd64
REMOTE_ENGINE ?= podman
REMOTE_BASE_DIR ?= /home/$(REMOTE_SSH_USER)/troleum
REMOTE_JSON_DIR ?= $(REMOTE_BASE_DIR)/json
REMOTE_ENV_FILE_LOCAL ?= .env.prod
REMOTE_ENV_FILE_REMOTE ?= .env
REMOTE_ENV_MODE ?= production
REMOTE_CONTAINER_NAME ?= troleum_app
REMOTE_HOST_PORT ?= 8080
REMOTE_CONTAINER_PORT ?= 8080
REMOTE_TMPFS ?= /tmp:rw,noexec,nosuid,nodev,size=64m
REMOTE_EXTRA_RUN_ARGS ?=
# The image runs as distroless's nonroot user. In a rootless container the
# host user maps to root, so the json volume must be owned by this uid (via
# podman unshare) for the app to save page files.
CONTAINER_UID ?= 65532
# Production saves fetched pages to $(REMOTE_JSON_DIR) and loads them at
# startup, so a deploy or restart serves the last data straight away instead
# of an empty map until both feeds have been fetched (about 2 minutes).
REMOTE_PAGE_FILES_ENABLED ?= 1
# The json volume is only created, made writable (by the container's user
# only) and mounted when page files are on; with them off, a production
# container has no writable persistent path.
ifneq ($(filter 1 true yes on,$(shell echo '$(strip $(REMOTE_PAGE_FILES_ENABLED))' | tr A-Z a-z)),)
REMOTE_JSON_MKDIR = $(REMOTE_JSON_DIR)
REMOTE_JSON_PREPARE = ssh $(REMOTE_CONN) "$(REMOTE_ENGINE) unshare chown -R $(CONTAINER_UID):$(CONTAINER_UID) $(REMOTE_JSON_DIR) && $(REMOTE_ENGINE) unshare chmod 700 $(REMOTE_JSON_DIR)"
REMOTE_JSON_VOLUME = -v $(REMOTE_JSON_DIR):/app/json:Z
else
REMOTE_JSON_MKDIR =
REMOTE_JSON_PREPARE = @echo "PAGE_FILES_ENABLED is off: not mounting $(REMOTE_JSON_DIR)"
REMOTE_JSON_VOLUME =
endif

GOAMD64 ?= v3
# Worked out once per make run (:=), so the image build and the deploy check
# see the same version.
ifndef ASSET_VERSION
ASSET_VERSION := $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)-$(shell date +%Y%m%d%H%M%S)
endif
# The public site, checked after each deploy (verify-remote).
REMOTE_PUBLIC_URL ?= https://troleum.org
VERIFY_TIMEOUT ?= 240

.PHONY: help build run run-local-data stop restart logs logs-app open clean test test-js rebuildrun \
	build-remote-image save-image send-image send-prod-env run-remote deploy-to-production deploy-testing-to-production delete-local-image-tar remote-logs verify-remote

help:
	@echo "Available targets:"
	@echo "  make build    - docker build the local image"
	@echo "  make run      - build and run the local app with .env loaded by docker run"
	@echo "  make run-local-data - update all the prices in json/ to recent times, then run the app"
	@echo "                  on just those saved pages, without fetching from the API (for local testing)"
	@echo "  make stop     - stop and remove the local container"
	@echo "  make restart  - stop, rebuild, and run again"
	@echo "  make logs     - follow local app logs"
	@echo "  make open     - open the site in your browser"
	@echo "  make clean    - stop the app and remove local images/tars"
	@echo "  make test     - run Go tests"
	@echo "  make test-js  - run frontend tests (needs Node 22+)"
	@echo "  make build-remote-image   - build the production runtime image for $(REMOTE_PLATFORM)"
	@echo "  make save-image           - save the production image to a tar file"
	@echo "  make send-image           - upload the image tar to the remote host"
	@echo "  make send-prod-env        - upload the selected remote env file to the remote host"
	@echo "  make run-remote           - load and run the container on the remote host with podman"
	@echo "  make deploy-to-production - test, build, ship, run on the remote host, and check the site is healthy"
	@echo "  make verify-remote        - check $(REMOTE_PUBLIC_URL) is up and healthy"
	@echo "  make deploy-testing-to-production - deploy to the production host using $(LOCAL_ENV_FILE) instead of .env.prod"
	@echo "  make remote-logs          - follow remote container logs"
	@echo ""
	@echo "Build tuning vars:"
	@echo "  GOAMD64=$(GOAMD64)"
	@echo "  ASSET_VERSION=$(ASSET_VERSION)"
	@echo "  LOCAL_ENV_FILE=$(LOCAL_ENV_FILE)"
	@echo "  LOCAL_TMPFS=$(LOCAL_TMPFS)"
	@echo "  MEMORY_LIMIT=$(MEMORY_LIMIT) GO_MEMORY_LIMIT=$(GO_MEMORY_LIMIT)"
	@echo "  REMOTE_SSH_USER=$(REMOTE_SSH_USER)"
	@echo "  REMOTE_ENV_FILE_LOCAL=$(REMOTE_ENV_FILE_LOCAL)"
	@echo "  REMOTE_ENV_MODE=$(REMOTE_ENV_MODE)"
	@echo "  REMOTE_TMPFS=$(REMOTE_TMPFS)"
	@echo "  REMOTE_EXTRA_RUN_ARGS=$(REMOTE_EXTRA_RUN_ARGS)"

build:
	docker build \
		--build-arg ASSET_VERSION=$(ASSET_VERSION) \
		--build-arg GOAMD64=$(GOAMD64) \
		--target runtime -t $(IMAGE_NAME) .

run: stop
	@test -f $(LOCAL_ENV_FILE) || { echo "missing $(LOCAL_ENV_FILE)"; exit 1; }
	mkdir -p $(LOCAL_JSON_DIR)
	$(MAKE) build
	docker run -d --name $(CONTAINER_NAME) --restart unless-stopped \
		--read-only \
		--tmpfs $(LOCAL_TMPFS) \
		--env-file $(LOCAL_ENV_FILE) \
		$(MEMORY_RUN_ARGS) \
		$(LOCAL_EXTRA_RUN_ARGS) \
		-p $(HOST_PORT):$(CONTAINER_PORT) \
		-v $(LOCAL_JSON_DIR):/app/json \
		$(IMAGE_NAME)
	@echo "Troleum running at http://localhost:$(HOST_PORT)"

# Update all the prices in json/ to recent times (see
# scripts/freshen_page_files.py), then run the app on just those saved pages.
# GOVAPI_ENABLED=0 and PAGE_FILES_ENABLED=1 override .env, so the API is never
# called and nothing overwrites the pages.
run-local-data:
	python3 scripts/freshen_page_files.py $(LOCAL_JSON_DIR)
	$(MAKE) run LOCAL_EXTRA_RUN_ARGS="-e GOVAPI_ENABLED=0 -e PAGE_FILES_ENABLED=1" HOST_PORT=8688

stop:
	docker rm -f $(CONTAINER_NAME) >/dev/null 2>&1 || true

restart: stop run

logs:
	docker logs -f $(CONTAINER_NAME)

logs-app: logs

open:
	open http://localhost:$(HOST_PORT)

test:
	go test ./app -count=1 -race

test-js:
	node --test 'tests/frontend/*.test.mjs'

clean: stop
	docker rmi -f $(IMAGE_NAME) >/dev/null 2>&1 || true
	rm -f $(REMOTE_IMAGE_TAR)

rebuildrun: test stop clean run logs

build-remote-image:
	docker buildx build --platform $(REMOTE_PLATFORM) \
		--build-arg ASSET_VERSION=$(ASSET_VERSION) \
		--build-arg GOAMD64=$(GOAMD64) \
		--target runtime --load -t $(REMOTE_IMAGE_NAME) .

save-image: build-remote-image
	docker save $(REMOTE_IMAGE_NAME) -o $(REMOTE_IMAGE_TAR)

send-image:
	ssh $(REMOTE_CONN) "mkdir -p $(REMOTE_BASE_DIR) $(REMOTE_JSON_MKDIR) && chmod 700 $(REMOTE_BASE_DIR)"
	scp $(REMOTE_IMAGE_TAR) $(REMOTE_CONN):$(REMOTE_BASE_DIR)/$(REMOTE_IMAGE_TAR)

send-prod-env:
	@test -f $(REMOTE_ENV_FILE_LOCAL) || { echo "missing $(REMOTE_ENV_FILE_LOCAL) for REMOTE_ENV_MODE=$(REMOTE_ENV_MODE)"; exit 1; }
	ssh $(REMOTE_CONN) "mkdir -p $(REMOTE_BASE_DIR) && chmod 700 $(REMOTE_BASE_DIR)"
	scp $(REMOTE_ENV_FILE_LOCAL) $(REMOTE_CONN):$(REMOTE_BASE_DIR)/$(REMOTE_ENV_FILE_REMOTE)
	ssh $(REMOTE_CONN) "chmod 600 $(REMOTE_BASE_DIR)/$(REMOTE_ENV_FILE_REMOTE)"

# The container runs as a systemd user service that restarts it when it
# stops. Stop the service before removing the container: otherwise systemd
# can recreate it in the moment before podman run, which then fails with
# "the container name is already in use".
REMOTE_SYSTEMD_ENV = uid=$$(id -u); export XDG_RUNTIME_DIR="/run/user/$$uid"; export DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$$uid/bus"
REMOTE_SERVICE = container-$(REMOTE_CONTAINER_NAME).service

run-remote:
	ssh $(REMOTE_CONN) "$(REMOTE_ENGINE) load -i $(REMOTE_BASE_DIR)/$(REMOTE_IMAGE_TAR)"
	ssh $(REMOTE_CONN) '$(REMOTE_SYSTEMD_ENV); systemctl --user stop $(REMOTE_SERVICE) 2>/dev/null || true'
	ssh $(REMOTE_CONN) "$(REMOTE_ENGINE) rm -f $(REMOTE_CONTAINER_NAME) >/dev/null 2>&1 || true"
	$(REMOTE_JSON_PREPARE)
	ssh $(REMOTE_CONN) "$(REMOTE_ENGINE) run -d --restart unless-stopped --read-only --tmpfs $(REMOTE_TMPFS) --platform $(REMOTE_PLATFORM) -p $(REMOTE_HOST_PORT):$(REMOTE_CONTAINER_PORT) $(REMOTE_JSON_VOLUME) --env-file $(REMOTE_BASE_DIR)/$(REMOTE_ENV_FILE_REMOTE) $(MEMORY_RUN_ARGS) -e PAGE_FILES_ENABLED=$(REMOTE_PAGE_FILES_ENABLED) $(REMOTE_EXTRA_RUN_ARGS) --replace --name $(REMOTE_CONTAINER_NAME) $(REMOTE_IMAGE_NAME)"
	ssh $(REMOTE_CONN) 'set -euo pipefail; $(REMOTE_SYSTEMD_ENV); mkdir -p ~/.config/systemd/user; $(REMOTE_ENGINE) generate systemd --name $(REMOTE_CONTAINER_NAME) --files --new; mv -f $(REMOTE_SERVICE) ~/.config/systemd/user/; systemctl --user daemon-reload; systemctl --user enable --now $(REMOTE_SERVICE)'
	ssh $(REMOTE_CONN) "rm -f $(REMOTE_BASE_DIR)/$(REMOTE_IMAGE_TAR)"

deploy-to-production: test save-image send-image send-prod-env run-remote delete-local-image-tar verify-remote

# Waits for the public site to serve this deploy's asset version with a
# healthy /api/stats, and fails the deploy if it does not within
# VERIFY_TIMEOUT seconds. Run on its own (make verify-remote) it only checks
# the site is healthy, as a fresh make has a new ASSET_VERSION.
verify-remote:
	scripts/check_site.sh --url $(REMOTE_PUBLIC_URL) --timeout $(VERIFY_TIMEOUT) \
		$(if $(filter verify-remote,$(MAKECMDGOALS)),,--version $(ASSET_VERSION))

deploy-testing-to-production:
	$(MAKE) deploy-to-production REMOTE_ENV_MODE=testing REMOTE_ENV_FILE_LOCAL=$(LOCAL_ENV_FILE)

delete-local-image-tar:
	rm -f $(REMOTE_IMAGE_TAR)

remote-logs:
	ssh $(REMOTE_CONN) "$(REMOTE_ENGINE) logs -f $(REMOTE_CONTAINER_NAME)"