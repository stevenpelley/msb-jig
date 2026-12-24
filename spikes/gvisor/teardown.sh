#!/bin/sh
docker rm -f gvhost; docker volume rm gvhost; docker rmi spike-sandbox spike-api
rm -rf "${SPIKE_CACHE:-/tmp/gvisor-spike}"
