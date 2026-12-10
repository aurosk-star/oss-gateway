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
    if [[ $language == zh ]]; then
        cat <<'HELP'
用法：bash deploy.sh [--dir 路径] [--s3] [--no-pull] [--lang zh|en]
                    [--interactive | --non-interactive] [--source HTTPS_URL] [--tag 版本]

--dir 路径           安装目录，默认 ~/.local/share/oss-gateway。
--s3                启用 S3，后续运行沿用此设置。
--no-pull           使用本机已有镜像。
--lang zh|en        指定向导语言，跳过语言选择。
--interactive       强制从终端启动向导。
--non-interactive   跳过向导，使用参数、环境变量或已有配置。别名为 --yes。
--source HTTPS_URL  指定 Compose 文件的 HTTPS 下载目录。
--tag 版本          API 和 Web 的镜像标签，默认使用发布资产对应的版本。

有终端时默认启动向导，无终端时直接按现有设置执行。
HELP
        return
    fi
    cat <<'HELP'
Usage: bash deploy.sh [--dir PATH] [--s3] [--no-pull] [--lang zh|en]
                     [--interactive | --non-interactive] [--source HTTPS_URL] [--tag VERSION]

--dir PATH          Deployment directory (default: ~/.local/share/oss-gateway).
--source HTTPS_URL  Directory containing compose.release.yml and compose.s3.yml.
                    Optional override for published release assets.
--tag VERSION       Shared API and Web image tag. Defaults to the asset version.
--s3                Enable S3 and save this choice for subsequent runs.
--no-pull           Start with images already loaded into Docker.
--lang zh|en        Select the language and skip the language prompt.
--interactive       Require a terminal and run the setup wizard.
--non-interactive   Use flags, environment variables or saved settings. Alias: --yes.

With a terminal the wizard runs by default. Without one the installer runs unattended.
Published assets provide the image names and Compose files. Optional initial
settings: APP_URL, WEB_BIND, WEB_PORT, S3_BIND, S3_PORT, RELEASE_SUBNET and
WEB_INTERNAL_IP. For later runs, edit release.env in the deployment directory.
COMPOSE_PROJECT_NAME selects the Compose project (default: oss-gateway).
HELP
}

message() {
    if [[ $language == zh ]]; then
        printf '%s' "$1"
    else
        printf '%s' "$2"
    fi
}

fail() {
    printf 'deploy.sh: ' >&2
    message "$1" "${2:-$1}" >&2
    printf '\n' >&2
    exit 1
}

ask() {
    local default=$1
    message "$2" "$3" >&2
    printf ' [%s] ' "$default" >&2
    IFS= read -r reply <&3 || fail '终端输入已中断。' 'Terminal input ended before confirmation.'
    reply=${reply:-$default}
}

ask_yes_no() {
    while true; do
        ask "$@"
        case $reply in
            y|Y|yes|YES|是) return 0 ;;
            n|N|no|NO|否) return 1 ;;
            *) message $'请输入 y 或 n。\n' $'Enter y or n.\n' >&2 ;;
        esac
    done
}

valid_port() {
    [[ $1 =~ ^[0-9]{1,5}$ ]] && ((10#$1 >= 1 && 10#$1 <= 65535))
}

valid_origin() {
    local origin_pattern='^https?://([a-zA-Z0-9.-]+|\[[a-fA-F0-9:]+\])(:([0-9]{1,5}))?$'
    [[ $1 =~ $origin_pattern ]] &&
        { [[ -z ${BASH_REMATCH[3]} ]] || valid_port "${BASH_REMATCH[3]}"; }
}

network_pattern='^[][a-zA-Z0-9.:/-]+$'
ask_port() {
    while true; do
        ask "$@"
        if valid_port "$reply"; then
            reply=$((10#$reply))
            return
        fi
        message $'请输入 1 到 65535 之间的端口。\n' $'Enter a port between 1 and 65535.\n' >&2
    done
}

ask_bind() {
    local bind_pattern='^([a-zA-Z0-9.-]+|\[[a-fA-F0-9:]+\])$'
    while true; do
        ask "$@"
        [[ $reply =~ $bind_pattern ]] && return
        message $'请输入有效的监听地址。\n' $'Enter a valid bind address.\n' >&2
    done
}

wizard() {
    local site_host default_url
    if [[ -z $language ]]; then
        while true; do
            ask 1 '请选择语言 / Select language (1 中文, 2 English)' '请选择语言 / Select language (1 中文, 2 English)'
            case $reply in
                1|zh|中文) language=zh; break ;;
                2|en|English|english) language=en; break ;;
                *) printf '%s\n' '请输入 1 或 2 / Enter 1 or 2.' >&2 ;;
            esac
        done
    fi
    message $'对象港部署向导\n' $'Object Harbor setup\n' >&2
    if ! "$directory_given"; then
        ask "$install_dir" '安装目录' 'Installation directory'
        case $reply in
            '~') install_dir=$HOME ;;
            '~/'*) install_dir=$HOME/${reply:2} ;;
            *) install_dir=$reply ;;
        esac
    fi
    if [[ -f $install_dir/release.env ]]; then
        existing_install=true
        message $'检测到已有配置，将沿用访问地址、端口和密钥。\n' \
            $'Existing installation found. The site address, ports and credentials will be reused.\n' >&2
    else
        ask_port "${WEB_PORT:-14327}" 'Web 端口' 'Web port'
        WEB_PORT=$reply
        ask_bind "${WEB_BIND:-127.0.0.1}" 'Web 监听地址' 'Web bind address'
        WEB_BIND=$reply
        site_host=$WEB_BIND
        case $site_host in
            0.0.0.0|'[::]') site_host=127.0.0.1 ;;
        esac
        default_url=${APP_URL:-http://$site_host:$WEB_PORT}
        while true; do
            ask "$default_url" '浏览器访问地址（含 http:// 或 https://）' 'Site URL (including http:// or https://)'
            if valid_origin "${reply%/}"; then
                APP_URL=${reply%/}
                break
            fi
            message $'请输入 HTTP 或 HTTPS 站点地址，地址需包含主机且只能带端口。\n' \
                $'Enter an HTTP or HTTPS origin with a host and optional port.\n' >&2
        done
    fi
    if [[ -f $install_dir/.s3-enabled ]]; then
        s3=true
    elif ! "$s3" && ask_yes_no n '启用 S3 兼容接口？(y/n)' 'Enable the S3-compatible endpoint? (y/n)'; then
        s3=true
    fi
    if "$s3" && ! "$existing_install"; then
        ask_port "${S3_PORT:-19000}" 'S3 端口' 'S3 port'
        S3_PORT=$reply
        ask_bind "${S3_BIND:-127.0.0.1}" 'S3 监听地址' 'S3 bind address'
        S3_BIND=$reply
    fi

    printf '\n%s %s\n' "$(message '安装目录' 'Installation directory')" "$install_dir" >&2
    if [[ -n $tag ]]; then
        printf '%s %s\n' "$(message '镜像版本' 'Image version')" "$tag" >&2
    fi
    if ! "$existing_install"; then
        printf '%s %s\n' "$(message '访问地址' 'Site URL')" "$APP_URL" >&2
        printf '%s %s:%s\n' "$(message 'Web 监听' 'Web listener')" "$WEB_BIND" "$WEB_PORT" >&2
        if "$s3"; then
            printf '%s %s:%s\n' "$(message 'S3 监听' 'S3 listener')" "$S3_BIND" "$S3_PORT" >&2
        fi
    fi
    if "$s3"; then
        message $'S3 已选择启用。\n' $'S3 will be enabled.\n' >&2
    else
        message $'S3 保持关闭。\n' $'S3 will remain disabled.\n' >&2
    fi
    if ! ask_yes_no n '确认部署？(y/n)' 'Proceed with deployment? (y/n)'; then
        message $'已取消部署。\n' $'Deployment cancelled.\n'
        exit 0
    fi
}

language=
mode=auto
show_help=false
directory_given=false
existing_install=false
install_dir=${XDG_DATA_HOME:-$HOME/.local/share}/oss-gateway
source_url=${DEPLOY_SOURCE:-}
tag=${RELEASE_TAG:-$DEFAULT_RELEASE_TAG}
s3=false
pull=true
while (($#)); do
    case $1 in
        --dir|--source|--tag|--lang)
            (($# >= 2)) && [[ -n $2 && $2 != --* ]] || fail "$1 需要参数。" "$1 requires a value"
            case $1 in
                --dir) install_dir=$2; directory_given=true ;;
                --source) source_url=${2%/} ;;
                --tag) tag=$2 ;;
                --lang)
                    [[ $2 == zh || $2 == en ]] || fail '语言须为 zh 或 en。' 'Language must be zh or en'
                    language=$2
                    ;;
            esac
            shift
            ;;
        --s3) s3=true ;;
        --no-pull) pull=false ;;
        --interactive) mode=interactive ;;
        --non-interactive|--yes) mode=unattended ;;
        --help|-h) show_help=true ;;
        *) fail "未知选项 $1" "Unknown option: $1" ;;
    esac
    shift
done

if "$show_help"; then
    usage
    exit 0
fi
[[ -z $tag || $tag =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$ ]] || fail '镜像版本无效。' 'Invalid release tag'
[[ -z $source_url || $source_url == https://* ]] || fail '--source 必须使用 HTTPS。' '--source must be an HTTPS URL'
if [[ $mode == interactive || ( $mode == auto && -t 0 && -t 2 ) ]]; then
    mode=interactive
    if ! { exec 3</dev/tty; } 2>/dev/null; then
        fail '交互式部署需要终端，请在终端中运行或使用 --non-interactive。' \
            'Interactive setup requires a terminal. Run from a terminal or use --non-interactive.'
    fi
    wizard
    exec 3<&-
fi
language=${language:-en}

command -v docker >/dev/null || fail '需要 Docker 和 Compose 插件。' 'Docker with the Compose plugin is required'
command -v flock >/dev/null || fail '需要 flock 命令。' 'flock is required'
docker compose version >/dev/null
docker info --format '{{.ServerVersion}}' >/dev/null

mkdir -p -- "$install_dir"
install_dir=$(cd -- "$install_dir" && pwd -P)
exec 9>"$install_dir/.deploy.lock"
flock -n 9 || fail "已有部署正在使用 $install_dir" "Another deployment is running in $install_dir"
stage=$(mktemp -d "$install_dir/.deploy.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT

env_file=$install_dir/release.env
if [[ $mode == interactive ]]; then
    if { "$existing_install" && [[ ! -f $env_file ]]; } ||
        { ! "$existing_install" && [[ -f $env_file ]]; }; then
        fail '安装目录的配置已变化，请重新运行向导。' 'Installation configuration changed. Run the wizard again.'
    fi
fi
release_file=$install_dir/compose.release.yml
s3_file=$install_dir/compose.s3.yml
s3_marker=$install_dir/.s3-enabled
project_file=$install_dir/.compose-project
project=${COMPOSE_PROJECT_NAME:-oss-gateway}
if [[ -f $project_file ]]; then
    saved_project=$(<"$project_file")
    [[ -z ${COMPOSE_PROJECT_NAME:-} || $saved_project == "$project" ]] ||
        fail "$install_dir 已绑定 Compose 项目 $saved_project" "Use the existing Compose project $saved_project for $install_dir"
    project=$saved_project
fi
[[ $project =~ ^[a-z0-9][a-z0-9_-]*$ ]] || fail 'COMPOSE_PROJECT_NAME 无效。' 'Invalid COMPOSE_PROJECT_NAME'

if [[ ! -f $env_file ]]; then
    existing_volumes=$(docker volume ls -q --filter "label=com.docker.compose.project=$project")
    [[ -z $existing_volumes ]] || fail "项目 $project 已有数据卷，请恢复 release.env 或使用其他 Compose 项目。" \
        "Project $project has existing volumes. Restore its release.env or use a different Compose project."
    [[ -n $tag ]] || fail '首次安装请指定 --tag。' 'Set --tag for a first install'
    # An optional registry port precedes a slash. The final component has no tag.
    api_image=${API_IMAGE:-$DEFAULT_API_IMAGE}
    web_image=${WEB_IMAGE:-$DEFAULT_WEB_IMAGE}
    for image in "$api_image" "$web_image"; do
        [[ $image =~ ^([a-z0-9.-]+(:[0-9]+)?/)?([a-z0-9._-]+/)*[a-z0-9._-]+$ ]] ||
            fail '请为 API_IMAGE 和 WEB_IMAGE 设置不含标签的镜像仓库名。' 'Set API_IMAGE and WEB_IMAGE to image repositories without tags'
    done
    web_port=${WEB_PORT:-14327}
    s3_port=${S3_PORT:-19000}
    for port in "$web_port" "$s3_port"; do
        valid_port "$port" || fail 'WEB_PORT 和 S3_PORT 必须在 1 到 65535 之间。' \
            'WEB_PORT and S3_PORT must be between 1 and 65535'
    done
    app_url=${APP_URL:-http://127.0.0.1:$web_port}
    valid_origin "$app_url" || fail 'APP_URL 必须是 HTTP 或 HTTPS 站点地址。' 'APP_URL must be an HTTP or HTTPS origin'
    command -v openssl >/dev/null || fail '首次安装需要 OpenSSL 生成密钥。' 'OpenSSL is required to generate first-install credentials'
    db_password=$(openssl rand -hex 24)
    config_secret=$(openssl rand -hex 32)
    admin_password=$(openssl rand -hex 18)
    {
        printf 'API_IMAGE=%s\nWEB_IMAGE=%s\nRELEASE_TAG=%s\n' "$api_image" "$web_image" "$tag"
        printf 'APP_URL=%s\nWEB_PORT=%s\nS3_PORT=%s\n' "$app_url" "$web_port" "$s3_port"
        printf 'POSTGRES_PASSWORD=%s\nCONFIG_SECRET=%s\nDEFAULT_ADMIN_PASSWORD=%s\n' "$db_password" "$config_secret" "$admin_password"
        for key in WEB_BIND S3_BIND RELEASE_SUBNET WEB_INTERNAL_IP; do
            value=${!key:-}
            if [[ -n $value ]]; then
                [[ $value =~ $network_pattern ]] || fail "$key 无效。" "Invalid $key"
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
    command -v curl >/dev/null || fail '--source 需要 curl。' 'curl is required with --source'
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
        [[ -f $script_dir/$file ]] || fail "请用 --source 指定 $file 的下载来源。" "Supply --source to download $file"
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

printf '%s %s\n%s %s\n' "$(message '部署完成，安装目录' 'Deployment ready in')" "$install_dir" \
    "$(message '配置文件' 'Configuration:')" "$env_file"
printf '%s\n' "$(message 'Web 和已启用的 S3 端口' 'Web and any enabled S3 bindings:')"
printf '%s\n' "$(message '首次安装的管理员账号为 admin，初始密码见配置文件中的 DEFAULT_ADMIN_PASSWORD。' \
    'For a new installation, sign in as admin. Find DEFAULT_ADMIN_PASSWORD in the configuration file.')"
"${compose[@]}" ps
