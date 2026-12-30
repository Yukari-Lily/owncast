#!/bin/sh
# Fix data directory permissions only for entries with mismatched ownership
find /app/data \( ! -user owncast -o ! -group owncast \) -exec chown -h owncast:owncast {} + 2>/dev/null || true
# Drop to owncast user and run the server
exec su-exec owncast /app/owncast "$@"
