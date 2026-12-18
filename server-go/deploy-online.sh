#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
compose=(docker compose --env-file .env -f docker-compose.yml)

docker compose version >/dev/null

image=${SCREEN_SERVER_IMAGE:-ghcr.io/love796-qaq/screen-server:latest}
docker pull "$image"
repo=${image%@*}
if [[ ${repo##*/} == *:* ]]; then
  repo=${repo%:*}
fi
# Read and deploy the same image even if the registry tag changes mid-deployment.
digests=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$image")
SCREEN_SERVER_IMAGE=$(grep -F -m 1 "$repo@" <<< "$digests")
export SCREEN_SERVER_IMAGE

deployment_tmp=$(mktemp -d .deployment.XXXXXX)
container=''
env_tmp=''
cleanup() {
  if [[ -n "$container" ]]; then docker rm "$container" >/dev/null; fi
  if [[ -n "$env_tmp" ]]; then rm -f -- "$env_tmp"; fi
  rm -f -- "$deployment_tmp/docker-compose.tailnet.yml" "$deployment_tmp/docker-compose.yml" "$deployment_tmp/online.env.example"
  rmdir -- "$deployment_tmp"
}
trap cleanup EXIT
container=$(docker create "$SCREEN_SERVER_IMAGE")
docker cp "$container:/deployment/docker-compose.yml" "$deployment_tmp/docker-compose.yml"
docker cp "$container:/deployment/docker-compose.tailnet.yml" "$deployment_tmp/docker-compose.tailnet.yml"
docker cp "$container:/deployment/online.env.example" "$deployment_tmp/online.env.example"
docker rm "$container" >/dev/null
container=''
test -s "$deployment_tmp/docker-compose.yml"
test -s "$deployment_tmp/online.env.example"

if [[ ! -e .env && ! -L .env ]]; then
  project=${COMPOSE_PROJECT_NAME:-remote-ops}
  existing_volumes=$(docker volume ls --quiet --filter "label=com.docker.compose.project=$project")
  if [[ -n "$existing_volumes" ]]; then
    echo "Existing volumes for $project found. Restore its original .env before starting." >&2
    exit 1
  fi

  printf 'Password for the initial administrator (admin): ' >&2
  IFS= read -rs admin_password
  printf '\nConfirm administrator password: ' >&2
  IFS= read -rs confirmation
  printf '\n' >&2
  if [[ -z "$admin_password" || "$admin_password" != "$confirmation" ]]; then
    echo 'Administrator passwords must be nonempty and match.' >&2
    exit 1
  fi

  password_bytes=$(printf '%s' "$admin_password" | wc -c)
  if ((password_bytes > 72)) || [[ ! "$admin_password" =~ [[:upper:]] || ! "$admin_password" =~ [[:lower:]] || ! "$admin_password" =~ [[:digit:]] || ! "$admin_password" =~ [[:punct:]] ]]; then
    echo 'Use uppercase and lowercase letters, a digit, and a symbol. Maximum: 72 bytes.' >&2
    exit 1
  fi

  # Double-quoted Compose dotenv values need quoting and interpolation escapes.
  admin_password=${admin_password//\\/\\\\}
  admin_password=${admin_password//\"/\\\"}
  admin_password=${admin_password//\$/\$\$}

  umask 077
  env_tmp=$(mktemp .env.XXXXXX)
  postgres_password=$(openssl rand -hex 24)
  ssh_secret=$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=')
  printf 'POSTGRES_PASSWORD=%s\nSSH_SECRET_KEY=%s\nINITIAL_ADMIN_USERNAME=admin\nINITIAL_ADMIN_PASSWORD="%s"\n' \
    "$postgres_password" "$ssh_secret" "$admin_password" > "$env_tmp"
  ln -T -- "$env_tmp" .env
  rm -f -- "$env_tmp"
  env_tmp=''
  unset postgres_password ssh_secret admin_password confirmation
  echo 'Created .env for this deployment.'
fi

# Compose normally gives exported shell variables priority over the saved file.
unset POSTGRES_PASSWORD SSH_SECRET_KEY INITIAL_ADMIN_USERNAME INITIAL_ADMIN_PASSWORD
case ${1:-} in
  --setup) export SCREEN_REQUIRE_MESH=false
    echo "Setup only: register the management node before enabling remote access." >&2 ;;
  '') export SCREEN_REQUIRE_MESH=true
    compose+=(-f docker-compose.tailnet.yml)
    candidate=(docker compose --project-directory "$PWD" --env-file .env -f "$deployment_tmp/docker-compose.yml" -f "$deployment_tmp/docker-compose.tailnet.yml")
    "${candidate[@]}" config --quiet
    "${candidate[@]}" pull management-node
    "${candidate[@]}" run --rm --no-deps -T server --check-headscale ;;
  *) echo 'Usage: deploy-online.sh [--setup]' >&2; exit 2 ;;
esac
docker compose --env-file .env -f "$deployment_tmp/docker-compose.yml" config --quiet
mv -T -- "$deployment_tmp/docker-compose.tailnet.yml" docker-compose.tailnet.yml
mv -T -- "$deployment_tmp/docker-compose.yml" docker-compose.yml
mv -T -- "$deployment_tmp/online.env.example" online.env.example
"${compose[@]}" up -d --wait
