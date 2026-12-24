#!/bin/sh
# in.sh <command...>: run a command in the sandbox
exec docker exec gvhost docker exec sb "$@"
