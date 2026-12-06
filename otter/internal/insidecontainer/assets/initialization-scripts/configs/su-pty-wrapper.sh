#!/bin/sh

# Drop su's own --pty option for su builds that lack it. Only options before
# `--` belong to su; everything after it is the user and their command, whose
# arguments (including a literal --pty) must pass through untouched.
end_of_options=0
for i do
  shift
  if [ "${end_of_options}" -eq 0 ]; then
    [ "${i}" = -- ] && end_of_options=1
    [ "${i}" = --pty ] && continue
  fi
  set -- "$@" "${i}"
done

# shellcheck disable=SC2117 # forwarding an interactive `su` invocation as-is (minus --pty), not running a fixed command via su
/bin/su "$@"
