#!/bin/sh
set -eu
if [ ! -f .env ]; then
  (umask 077; cp .env.example .env)
fi
if grep -q '^CONTINUUM_KEY=$' .env; then
  key=$(openssl rand -hex 32)
  password=$(openssl rand -hex 20)
  tmp=$(mktemp ./.env.XXXXXX)
  trap 'rm -f "$tmp"' EXIT HUP INT TERM
  awk -v key="$key" -v pw="$password" -v uid="$(id -u)" -v gid="$(id -g)" '
    /^CONTINUUM_KEY=$/ {$0="CONTINUUM_KEY=" key}
    /^POSTGRES_PASSWORD=$/ {$0="POSTGRES_PASSWORD=" pw}
    /^DATABASE_URL=$/ {$0="DATABASE_URL=postgres://continuum:" pw "@db:5432/continuum?sslmode=disable"}
    /^LOCAL_UID=/ {$0="LOCAL_UID=" uid}
    /^LOCAL_GID=/ {$0="LOCAL_GID=" gid}
    { print }
  ' .env > "$tmp"
  mv "$tmp" .env
fi
