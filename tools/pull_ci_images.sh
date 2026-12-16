#!/usr/bin/env bash
# GitHub 托管执行器共享 Docker Hub 拉取额度。仅在 CI 中预热，保留测试夹具使用的原始标签。
set -euo pipefail

for image in "$@"; do
  case "$image" in
    testcontainers/*) mirror="mirror.gcr.io/$image" ;;
    *) mirror="public.ecr.aws/docker/library/$image" ;;
  esac
  if docker pull "$mirror"; then
    docker tag "$mirror" "$image"
  else
    docker pull "$image"
  fi
done
