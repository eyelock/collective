# security-scanner — SkillSpector sidecar (ADR-0143).
#
# Owns the only Python/Docker-adjacent surface this feature needs: the
# gateway never touches Docker or a foreign runtime, it just makes a plain
# internal HTTP call to this container (collective-compose service name
# `security-scanner`). Static analysis only (--no-llm) — free, local,
# deterministic; no API key, no NVIDIA account.
#
# Build with:
#   docker build -f services/security-scanner/Dockerfile -t collective-security-scanner:dev .

# Build stage: SkillSpector's dependency yara-python has no wheel on every
# platform (linux/arm64 builds it from source), so the toolchain lives here and
# never reaches the runtime image.
FROM python:3.15-slim AS build

# git is required by `uv tool install` pulling SkillSpector straight from its
# GitHub source (no PyPI release exists yet).
RUN apt-get update && apt-get install -y --no-install-recommends git build-essential \
    && rm -rf /var/lib/apt/lists/*

# Pinned to the commit of the v2.14.0 tag so the image does not float on
# SkillSpector's default branch.
ARG SKILLSPECTOR_REF=507556b02a3025923859f9e6bc3b539d46ef8c4e
RUN pip install --no-cache-dir uv \
    && uv tool install "git+https://github.com/NVIDIA/skillspector.git@${SKILLSPECTOR_REF}"

FROM python:3.15-slim

RUN apt-get update && apt-get install -y --no-install-recommends curl ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# Same base image, so the tool venv's interpreter links resolve unchanged.
COPY --from=build /root/.local /root/.local
RUN ln -s /root/.local/bin/skillspector /usr/local/bin/skillspector

# PyJWT[crypto] verifies the gateway's RS256 call-tokens against its JWKS
# (ADR-0031 item 3) — the only auth dependency /scan needs.
RUN pip install --no-cache-dir "PyJWT[crypto]"

WORKDIR /app
COPY services/security-scanner/app.py .

EXPOSE 7700
HEALTHCHECK --interval=10s --timeout=5s --retries=6 --start-period=10s \
    CMD curl -fs http://127.0.0.1:7700/health || exit 1

ENTRYPOINT ["python3", "app.py"]
