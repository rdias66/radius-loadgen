#!/bin/sh

set -e

POOL_NAME="${IPPOOL_NAME:-local}"

case "${IPPOOL_PRESET:-private}" in
    cgnat)
        START_IP="${IPPOOL_START:-100.64.0.1}"
        END_IP="${IPPOOL_END:-100.64.127.254}"
        ;;
    *)
        START_IP="${IPPOOL_START:-10.100.0.1}"
        END_IP="${IPPOOL_END:-10.100.127.254}"
        ;;
esac

echo "seed-ippool: pool='${POOL_NAME}' preset='${IPPOOL_PRESET:-private}' range=${START_IP}–${END_IP}"

psql -v ON_ERROR_STOP=1 \
     --username "$POSTGRES_USER" \
     --dbname   "$POSTGRES_DB" \
     -v pool_name="${POOL_NAME}" \
     -v start_ip="${START_IP}" \
     -v end_ip="${END_IP}" <<-'EOSQL'
INSERT INTO radippool (pool_name, framedipaddress, expiry_time)
SELECT
    :'pool_name',
    address,
    'epoch'::timestamp
FROM (
    SELECT (:'start_ip'::inet + (n - 1))::inet AS address
    FROM generate_series(1, (:'end_ip'::inet - :'start_ip'::inet) + 1) AS n
) AS wanted
WHERE NOT EXISTS (
    SELECT 1 FROM radippool r
    WHERE r.framedipaddress = wanted.address
      AND r.pool_name = :'pool_name'
);

SELECT pool_name, COUNT(*) AS pool_size FROM radippool GROUP BY pool_name;
EOSQL
