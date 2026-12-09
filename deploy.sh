#!/usr/bin/env bash
set -euo pipefail
umask 077

# The release packager fills in the image references and Compose manifests.
DEFAULT_API_IMAGE=
DEFAULT_WEB_IMAGE=
DEFAULT_RELEASE_TAG=
PACKAGED_RELEASE_COMPOSE=
PACKAGED_S3_COMPOSE=

usage() {
    cat <<'HELP'
Usage: bash deploy.sh [--dir PATH] [--source HTTPS_URL] [--tag VERSION] [--s3] [--no-pull]

--dir PATH          Deployment directory (default: ~/.local/share/oss-gateway).
--source HTTPS_URL  Directory containing compose.release.yml and compose.s3.yml.
                    Optional override for published release assets.
--tag VERSION       Shared API and Web image tag. Defaults to the asset version.
--s3                Enable S3 and save this choice for subsequent runs.
--no-pull           Start with images already loaded into Docker.

Published assets provide the image names and Compose files. Optional initial
settings: APP_URL, WEB_BIND, WEB_PORT, S3_BIND, S3_PORT, RELEASE_SUBNET and
WEB_INTERNAL_IP. For later runs, edit release.env in the deployment directory.
COMPOSE_PROJECT_NAME selects the Compose project (default: oss-gateway).
HELP
}

fail() {
    printf 'deploy.sh: %s\n' "$*" >&2
    exit 1
}

install_dir=${XDG_DATA_HOME:-$HOME/.local/share}/oss-gateway
source_url=${DEPLOY_SOURCE:-}
tag=${RELEASE_TAG:-$DEFAULT_RELEASE_TAG}
s3=false
pull=true
while (($#)); do
    case $1 in
        --dir|--source|--tag)
            (($# >= 2)) && [[ -n $2 && $2 != --* ]] || fail "$1 requires a value"
            case $1 in
                --dir) install_dir=$2 ;;
                --source) source_url=${2%/} ;;
                --tag) tag=$2 ;;
            esac
            shift
            ;;
        --s3) s3=true ;;
        --no-pull) pull=false ;;
        --help|-h) usage; exit 0 ;;
        *) fail "Unknown option: $1" ;;
    esac
    shift
done

[[ -z $tag || $tag =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$ ]] || fail 'Invalid release tag'
[[ -z $source_url || $source_url == https://* ]] || fail '--source must be an HTTPS URL'
command -v docker >/dev/null || fail 'Docker with the Compose plugin is required'
command -v flock >/dev/null || fail 'flock is required'
docker compose version >/dev/null
docker info --format '{{.ServerVersion}}' >/dev/null

mkdir -p -- "$install_dir"
install_dir=$(cd -- "$install_dir" && pwd -P)
exec 9>"$install_dir/.deploy.lock"
flock -n 9 || fail "Another deployment is running in $install_dir"
stage=$(mktemp -d "$install_dir/.deploy.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT

env_file=$install_dir/release.env
release_file=$install_dir/compose.release.yml
s3_file=$install_dir/compose.s3.yml
s3_marker=$install_dir/.s3-enabled
project_file=$install_dir/.compose-project
project=${COMPOSE_PROJECT_NAME:-oss-gateway}
if [[ -f $project_file ]]; then
    saved_project=$(<"$project_file")
    [[ -z ${COMPOSE_PROJECT_NAME:-} || $saved_project == "$project" ]] ||
        fail "Use the existing Compose project $saved_project for $install_dir"
    project=$saved_project
fi
[[ $project =~ ^[a-z0-9][a-z0-9_-]*$ ]] || fail 'Invalid COMPOSE_PROJECT_NAME'

if [[ ! -f $env_file ]]; then
    existing_volumes=$(docker volume ls -q --filter "label=com.docker.compose.project=$project")
    [[ -z $existing_volumes ]] || fail "Project $project has existing volumes. Restore its release.env or use a different Compose project."
    [[ -n $tag ]] || fail 'Set --tag for a first install'
    # An optional registry port precedes a slash. The final component has no tag.
    api_image=${API_IMAGE:-$DEFAULT_API_IMAGE}
    web_image=${WEB_IMAGE:-$DEFAULT_WEB_IMAGE}
    for image in "$api_image" "$web_image"; do
        [[ $image =~ ^([a-z0-9.-]+(:[0-9]+)?/)?([a-z0-9._-]+/)*[a-z0-9._-]+$ ]] ||
            fail 'Set API_IMAGE and WEB_IMAGE to image repositories without tags'
    done
    web_port=${WEB_PORT:-14327}
    s3_port=${S3_PORT:-19000}
    for port in "$web_port" "$s3_port"; do
        [[ $port =~ ^[0-9]{1,5}$ ]] && ((10#$port >= 1 && 10#$port <= 65535)) ||
            fail 'WEB_PORT and S3_PORT must be between 1 and 65535'
    done
    app_url=${APP_URL:-http://127.0.0.1:$web_port}
    origin_pattern='^https?://([a-zA-Z0-9.-]+|\[[a-fA-F0-9:]+\])(:[0-9]{1,5})?$'
    [[ $app_url =~ $origin_pattern ]] || fail 'APP_URL must be an HTTP or HTTPS origin'
    command -v openssl >/dev/null || fail 'OpenSSL is required to generate first-install credentials'
    db_password=$(openssl rand -hex 24)
    config_secret=$(openssl rand -hex 32)
    admin_password=$(openssl rand -hex 18)
    {
        printf 'API_IMAGE=%s\nWEB_IMAGE=%s\nRELEASE_TAG=%s\n' "$api_image" "$web_image" "$tag"
        printf 'APP_URL=%s\nWEB_PORT=%s\nS3_PORT=%s\n' "$app_url" "$web_port" "$s3_port"
        printf 'POSTGRES_PASSWORD=%s\nCONFIG_SECRET=%s\nDEFAULT_ADMIN_PASSWORD=%s\n' "$db_password" "$config_secret" "$admin_password"
        network_pattern='^[][a-zA-Z0-9.:/-]+$'
        for key in WEB_BIND S3_BIND RELEASE_SUBNET WEB_INTERNAL_IP; do
            value=${!key:-}
            if [[ -n $value ]]; then
                [[ $value =~ $network_pattern ]] || fail "Invalid $key"
                printf '%s=%s\n' "$key" "$value"
            fi
        done
    } > "$stage/release.env"
elif [[ -n $tag ]]; then
    awk -v tag="$tag" '
        /^[[:space:]]*(export[[:space:]]+)?RELEASE_TAG[[:space:]]*[=:]/ {
            if (!wrote) print "RELEASE_TAG=" tag
            wrote = 1
            next
        }
        { print }
        END { if (!wrote) print "RELEASE_TAG=" tag }
    ' "$env_file" > "$stage/release.env"
fi

if [[ -n $source_url ]]; then
    command -v curl >/dev/null || fail 'curl is required with --source'
    for file in compose.release.yml compose.s3.yml; do
        curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
            --retry 2 --connect-timeout 10 --max-time 60 --output "$stage/$file" "$source_url/$file"
    done
elif [[ -n $PACKAGED_RELEASE_COMPOSE && -n $PACKAGED_S3_COMPOSE ]]; then
    printf '%s' "$PACKAGED_RELEASE_COMPOSE" > "$stage/compose.release.yml"
    printf '%s' "$PACKAGED_S3_COMPOSE" > "$stage/compose.s3.yml"
elif [[ ! -f $release_file || ! -f $s3_file ]]; then
    script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
    for file in compose.release.yml compose.s3.yml; do
        [[ -f $install_dir/$file ]] && continue
        [[ -f $script_dir/$file ]] || fail "Supply --source to download $file"
        cp -- "$script_dir/$file" "$stage/$file"
    done
fi

# Compose gives shell variables precedence over --env-file. Use the saved
# deployment settings even when the invoking shell still has first-run values.
unset API_IMAGE WEB_IMAGE RELEASE_TAG APP_URL APP_URLS WEB_BIND WEB_PORT S3_BIND S3_PORT \
    RELEASE_SUBNET WEB_INTERNAL_IP POSTGRES_PASSWORD CONFIG_SECRET DEFAULT_ADMIN_USERNAME \
    DEFAULT_ADMIN_PASSWORD IMAGE_IMPORT_DNS_TLS STORAGE_PRIVATE_ENDPOINTS S3_LISTEN_ADDR \
    METRICS_TOKEN WEB_TRUSTED_PROXY

[[ ! -f $s3_marker ]] || s3=true
compose=(docker compose --project-name "$project" --project-directory "$install_dir")
candidate_env=$env_file
candidate_release=$release_file
candidate_s3=$s3_file
[[ ! -f $stage/release.env ]] || candidate_env=$stage/release.env
[[ ! -f $stage/compose.release.yml ]] || candidate_release=$stage/compose.release.yml
[[ ! -f $stage/compose.s3.yml ]] || candidate_s3=$stage/compose.s3.yml
candidate=("${compose[@]}" --env-file "$candidate_env" -f "$candidate_release")
if "$s3" || [[ -f $stage/compose.s3.yml ]]; then
    "${candidate[@]}" -f "$candidate_s3" config --quiet
fi
if "$s3"; then
    candidate+=(-f "$candidate_s3")
fi
"${candidate[@]}" config --quiet
if "$pull"; then
    "${candidate[@]}" pull --policy always
fi

# Keep the configuration used by any containers created by up, even if a
# health check fails. Retry with the same database credentials and volumes.
printf '%s\n' "$project" > "$stage/.compose-project"
for file in .compose-project compose.release.yml compose.s3.yml release.env; do
    [[ ! -f $stage/$file ]] || mv -f -- "$stage/$file" "$install_dir/$file"
done
compose+=(--env-file "$env_file" -f "$release_file")
if "$s3"; then
    touch "$s3_marker"
    compose+=(-f "$s3_file")
fi
"${compose[@]}" up -d --no-build --pull never --wait --wait-timeout 240

printf 'Deployment ready in %s\nConfiguration: %s\n' "$install_dir" "$env_file"
printf 'Web and any enabled S3 bindings:\n'
"${compose[@]}" ps
