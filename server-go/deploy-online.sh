#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
compose=(docker compose --env-file .env -f docker-compose.yml)

if [[ ! -f docker-compose.yml ]]; then
  echo 'Place docker-compose.yml beside this script.' >&2
  exit 1
fi
docker compose version >/dev/null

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
  trap 'rm -f -- "$env_tmp"' EXIT
  postgres_password=$(openssl rand -hex 24)
  ssh_secret=$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=')
  printf 'POSTGRES_PASSWORD=%s\nSSH_SECRET_KEY=%s\nINITIAL_ADMIN_USERNAME=admin\nINITIAL_ADMIN_PASSWORD="%s"\n' \
    "$postgres_password" "$ssh_secret" "$admin_password" > "$env_tmp"
  ln -T -- "$env_tmp" .env
  rm -f -- "$env_tmp"
  trap - EXIT
  unset postgres_password ssh_secret admin_password confirmation
  echo 'Created .env for this deployment.'
fi

# Compose normally gives exported shell variables priority over the saved file.
unset POSTGRES_PASSWORD SSH_SECRET_KEY INITIAL_ADMIN_USERNAME INITIAL_ADMIN_PASSWORD
"${compose[@]}" up -d --wait
