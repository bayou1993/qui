#!/bin/sh
# Build qui (fork with Transmission seam) and hot-swap it into the running
# Berlin container, keeping the upstream binary as rollback.
set -e
export PATH=/srv/dsh/workspace/.toolchains/go1.27.4/bin:$PATH
cd /srv/dsh/workspace/qui-src

CGO_ENABLED=0 go build -o /tmp/qui-tr ./cmd/qui
echo "built: $(ls -la /tmp/qui-tr | awk '{print $5}') bytes"

scp -o ControlPath=$HOME/.cache/.ap/nas.sock /tmp/qui-tr test@192.168.1.35:/tmp/qui-tr
~/.local/bin/nas 'scp -i /vol3/1000/2T/DSH/PZ/bero.key -o StrictHostKeyChecking=accept-new /tmp/qui-tr root@10.10.10.1:/tmp/qui-tr2'

~/.local/bin/berlin-root <<'EOF'
if [ ! -f /opt/qui/qui.upstream.bak ]; then
	docker cp qui:/usr/local/bin/qui /opt/qui/qui.upstream.bak
fi
docker cp /tmp/qui-tr2 qui:/usr/local/bin/qui
docker restart qui
sleep 5
docker ps --filter name=qui --format '{{.Names}} {{.Status}}'
docker logs --tail 5 qui 2>&1 | tail -5
EOF