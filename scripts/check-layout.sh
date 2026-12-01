#!/usr/bin/env bash
# Layout check (docs/decisions/0006): every tracked or untracked-but-not-ignored
# file must sit in an allowed place. Run by `make check`.
#
# The allowlists below mirror the plan's File structure table. Adding a
# directory or root file is a change to a shared file, made by the
# orchestrator, never by a task.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

# Files allowed at the repository root.
root_files=(
	.gitignore
	.golangci.yml
	.goreleaser.yaml
	AGENTS.md
	CHANGELOG.md
	CLAUDE.md
	Makefile
	LICENSE
	PROGRESS.md
	README.md
	go.mod
	go.sum
	lefthook.yml
)

# Top-level directories allowed to hold files.
top_dirs=(cmd internal e2e testdata docs scripts .github macos)

# Packages allowed under internal/ (plan File structure table).
internal_pkgs=(model config sanitize decision precedent task message route team store state transcript hook tmux fleet attention notify deliver mcp ui install usage export linear latency gitops lifecycle review testkit appsession)

# Commands allowed under cmd/.
cmd_dirs=(curia)

# Directories allowed to contain Go source.
go_dirs=(cmd internal e2e)

in_list() {
	local needle=$1
	shift
	local item
	for item in "$@"; do
		[[ $item == "$needle" ]] && return 0
	done
	return 1
}

violations=()

while IFS= read -r -d '' path; do
	# Skip files deleted from the working tree but still in the index.
	[[ -e $path ]] || continue

	if [[ $path != */* ]]; then
		in_list "$path" "${root_files[@]}" || violations+=("$path: file not allowed at the repository root")
		continue
	fi

	top=${path%%/*}
	if ! in_list "$top" "${top_dirs[@]}"; then
		violations+=("$path: top-level directory '$top/' is not allowed")
		continue
	fi

	rest=${path#*/}
	case $top in
	internal)
		pkg=${rest%%/*}
		if [[ $rest != */* ]] || ! in_list "$pkg" "${internal_pkgs[@]}"; then
			violations+=("$path: 'internal/$pkg' is not a package in the plan's File structure table")
			continue
		fi
		;;
	cmd)
		sub=${rest%%/*}
		if [[ $rest != */* ]] || ! in_list "$sub" "${cmd_dirs[@]}"; then
			violations+=("$path: only cmd/curia/ is allowed under cmd/")
			continue
		fi
		;;
	esac

	if [[ $path == *.go ]] && ! in_list "$top" "${go_dirs[@]}"; then
		violations+=("$path: Go source is only allowed under cmd/, internal/ and e2e/")
	fi
done < <(git ls-files -z --cached --others --exclude-standard)

# Go refuses to build a module zip (so `go install ...@version` fails for every
# user) when a tracked path has a character or shape that
# golang.org/x/mod/module.CheckFilePath rejects. Check tracked paths only.
bad_chars='["'"'"'*<>?`|\\:]'
while IFS= read -r -d '' path; do
	if ! printf '%s' "$path" | iconv -f UTF-8 -t UTF-8 >/dev/null 2>&1; then
		violations+=("$path: path is not valid UTF-8 (Go module zips reject it)")
		continue
	fi
	if printf '%s' "$path" | grep -q "$bad_chars"; then
		violations+=("$path: path has a character Go module zips reject (one of \" ' * < > ? \` | \\ :)")
	fi
	# A path element with a leading or trailing space, or a trailing dot.
	if printf '%s' "$path" | grep -Eq '(^|/)( [^/]*|[^/]* |[^/]*\.)(/|$)'; then
		violations+=("$path: path element has a leading or trailing space or a trailing dot (Go module zips reject it)")
	fi
done < <(git ls-files -z)

if ((${#violations[@]} > 0)); then
	echo "layout check failed:" >&2
	printf '  %s\n' "${violations[@]}" >&2
	echo "Throwaway files belong in .scratch/ (gitignored). See AGENTS.md." >&2
	exit 1
fi

echo "layout check passed"
