#!/bin/bash
docker info -f 'driver={{.Driver}} {{.DriverStatus}}'; stat -f -c 'fs=%T' /var/lib/docker; docker images -q | wc -l; du -sm /var/lib/docker 2>/dev/null | cut -f1
