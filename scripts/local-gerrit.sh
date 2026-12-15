#!/usr/bin/env bash
set -euo pipefail

GERRIT_IMAGE="${GERRIT_IMAGE:-gerritcodereview/gerrit:3.6.8}"
GERRIT_CONTAINER="${GERRIT_CONTAINER:-ger-local-gerrit}"
GERRIT_PORT="${GERRIT_PORT:-18080}"
GERRIT_PORTLESS="${GERRIT_PORTLESS:-auto}"
GERRIT_PORTLESS_NAME="${GERRIT_PORTLESS_NAME:-ger-gerrit}"
GERRIT_LOCAL_URL="http://127.0.0.1:${GERRIT_PORT}"
STATE_FILE="${TMPDIR:-/tmp}/ger-local-gerrit-${GERRIT_PORT}.env"

cmd="${1:-status}"

require_docker() {
  if ! command -v docker >/dev/null 2>&1; then
    echo "error: docker is required to run local Gerrit" >&2
    exit 1
  fi
  if ! docker info >/dev/null 2>&1; then
    echo "error: docker daemon is not running (try: orbctl start or colima start)" >&2
    exit 1
  fi
}

use_portless() {
  case "${GERRIT_PORTLESS}" in
    0|false|no) return 1 ;;
    1|true|yes)
      command -v portless >/dev/null 2>&1 && return 0
      echo "error: GERRIT_PORTLESS=${GERRIT_PORTLESS} requested but portless is not installed" >&2
      exit 1
      ;;
    auto)
      command -v portless >/dev/null 2>&1 && portless list >/dev/null 2>&1
      return $?
      ;;
    *)
      echo "error: invalid GERRIT_PORTLESS=${GERRIT_PORTLESS} (expected auto, 1, or 0)" >&2
      exit 64
      ;;
  esac
}

strip_xssi() {
  sed '1{/^)]}\x27$/d;}'
}

wait_ready() {
  local probe_url="$1"
  local deadline=$((SECONDS + 90))
  while (( SECONDS < deadline )); do
    if curl -fsS "${probe_url}/config/server/version" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "error: timed out waiting for local Gerrit at ${probe_url}" >&2
  docker logs --tail 40 "${GERRIT_CONTAINER}" >&2 || true
  exit 1
}

bootstrap_accounts() {
  local api_url="$1"
  local cookies
  cookies="$(mktemp "${TMPDIR:-/tmp}/ger-gerrit-cookies.XXXXXX")"
  trap 'rm -f "${cookies:-}"' RETURN

  # Log in as built-in administrator (account 1000000) under DEVELOPMENT_BECOME_ANY_ACCOUNT,
  # then fetch PolyGerrit root with the session cookie to obtain XSRF_TOKEN.
  curl -fsS -c "${cookies}" "${api_url}/login/%2F?account_id=1000000" >/dev/null
  curl -fsS -b "${cookies}" -c "${cookies}" "${api_url}/" >/dev/null

  local xsrf
  xsrf="$(awk '$6 == "XSRF_TOKEN" { print $7 }' "${cookies}" | tail -n 1)"
  if [[ -z "${xsrf}" ]]; then
    echo "error: failed to obtain XSRF_TOKEN cookie from local Gerrit" >&2
    exit 1
  fi

  local admin_pass_json admin_pass
  admin_pass_json="$(curl -fsS -X PUT \
    -b "${cookies}" \
    -H "X-Gerrit-Auth: ${xsrf}" \
    -H "Content-Type: application/json" \
    -d '{"generate":true}' \
    "${api_url}/a/accounts/self/password.http" | strip_xssi)"
  admin_pass="${admin_pass_json#\"}"
  admin_pass="${admin_pass%\"}"
  if [[ -z "${admin_pass}" ]]; then
    echo "error: failed to generate admin HTTP password (response: ${admin_pass_json})" >&2
    exit 1
  fi

  # Verify Basic Auth works for admin.
  curl -fsS -u "admin:${admin_pass}" "${api_url}/a/accounts/self" >/dev/null

  # Create a second synthetic reviewer account ("bob") for reviewer/attention tests.
  local bob_pass="bob-local-test-pass"
  curl -fsS -X PUT \
    -u "admin:${admin_pass}" \
    -H "Content-Type: application/json" \
    -d "{\"name\":\"Bob Reviewer\",\"email\":\"bob@example.com\",\"http_password\":\"${bob_pass}\"}" \
    "${api_url}/a/accounts/bob" >/dev/null

  # Verify Basic Auth works for bob too.
  curl -fsS -u "bob:${bob_pass}" "${api_url}/a/accounts/self" >/dev/null

  umask 077
  cat > "${STATE_FILE}" <<EOF
export GER_INTEGRATION_HOST='${api_url}'
export GER_INTEGRATION_USERNAME='admin'
export GER_INTEGRATION_PASSWORD='${admin_pass}'
export GER_INTEGRATION_REVIEWER='bob'
export GER_INTEGRATION_REVIEWER_PASSWORD='${bob_pass}'
EOF
}

case "${cmd}" in
  up)
    require_docker
    docker rm -f "${GERRIT_CONTAINER}" >/dev/null 2>&1 || true
    rm -f "${STATE_FILE}"

    public_url="${GERRIT_LOCAL_URL}"
    docker_env=(-e "CANONICAL_WEB_URL=${public_url}/")
    if use_portless; then
      portless alias "${GERRIT_PORTLESS_NAME}" "${GERRIT_PORT}" --force >/dev/null 2>&1 \
        || portless alias "${GERRIT_PORTLESS_NAME}" "${GERRIT_PORT}" >/dev/null
      public_url="$(portless get "${GERRIT_PORTLESS_NAME}")"
      public_url="${public_url%/}"
      docker_env=(-e "CANONICAL_WEB_URL=${public_url}/")
      if [[ "${public_url}" == https://* ]]; then
        docker_env+=(-e "HTTPD_LISTEN_URL=proxy-https://*:8080/")
      else
        docker_env+=(-e "HTTPD_LISTEN_URL=proxy-http://*:8080/")
      fi
    fi

    echo "Starting local Gerrit (${GERRIT_IMAGE}) at ${public_url} (127.0.0.1:${GERRIT_PORT})..." >&2
    docker run -d --rm \
      --name "${GERRIT_CONTAINER}" \
      -p "127.0.0.1:${GERRIT_PORT}:8080" \
      "${docker_env[@]}" \
      "${GERRIT_IMAGE}" >/dev/null
    wait_ready "${public_url}"
    bootstrap_accounts "${public_url}"
    version="$(curl -fsS "${public_url}/config/server/version" | strip_xssi | tr -d '"')"
    echo "Local Gerrit ${version} ready at ${public_url} (PolyGerrit UI + REST API)" >&2
    echo "State saved to ${STATE_FILE}" >&2
    ;;
  down)
    require_docker
    docker rm -f "${GERRIT_CONTAINER}" >/dev/null 2>&1 || true
    if command -v portless >/dev/null 2>&1; then
      portless alias --remove "${GERRIT_PORTLESS_NAME}" >/dev/null 2>&1 || true
    fi
    rm -f "${STATE_FILE}"
    echo "Stopped local Gerrit (${GERRIT_CONTAINER})" >&2
    ;;
  env)
    if [[ ! -f "${STATE_FILE}" ]]; then
      echo "error: no local Gerrit state file at ${STATE_FILE}; run '$0 up' first" >&2
      exit 1
    fi
    cat "${STATE_FILE}"
    ;;
  status)
    if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx "${GERRIT_CONTAINER}"; then
      url="${GERRIT_LOCAL_URL}"
      if [[ -f "${STATE_FILE}" ]]; then
        state_url="$(sed -n "s/^export GER_INTEGRATION_HOST='\(.*\)'$/\1/p" "${STATE_FILE}")"
        [[ -n "${state_url}" ]] && url="${state_url}"
      fi
      version="$(curl -fsS "${url}/config/server/version" 2>/dev/null | strip_xssi | tr -d '"' || echo "starting")"
      echo "running: ${GERRIT_CONTAINER} at ${url} (version: ${version})"
    else
      echo "stopped: ${GERRIT_CONTAINER}"
      exit 1
    fi
    ;;
  *)
    echo "usage: $0 {up|down|env|status}" >&2
    exit 64
    ;;
esac
