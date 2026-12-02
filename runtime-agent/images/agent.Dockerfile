FROM python:3.13-slim-bookworm
WORKDIR /app
COPY runtime-agent/requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt \
    && install -d -m 0700 /run/cellestial-tls \
    && install -d -m 0700 -o 65531 -g 65532 /var/lib/cellestial-agent
COPY runtime-agent/src/runtime_agent ./runtime_agent
COPY runtime-agent/images/local-agent-entrypoint.sh /usr/local/bin/local-agent-entrypoint
ENV TLS_CA_FILE=/run/cellestial-tls/ca.crt \
    TLS_CERT_FILE=/run/cellestial-tls/agent.crt \
    TLS_KEY_FILE=/run/cellestial-tls/agent.key
ENTRYPOINT ["/bin/sh", "/usr/local/bin/local-agent-entrypoint"]
