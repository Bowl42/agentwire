# A throwaway image for the ACP slice: a real ACP agent (agy), a synthetic Gemini model and a driver.
# The installer fetches the current agy release; the capture records its version.
FROM debian:12-slim
RUN apt-get update -qq && apt-get install -y -qq curl ca-certificates >/dev/null && rm -rf /var/lib/apt/lists/* \
 && curl -fsSL https://antigravity.google/cli/install.sh | bash -s -- --dir /usr/local/bin
COPY bin/fakemodel bin/driver /usr/local/bin/
COPY entry.sh /usr/local/bin/entry.sh
ENTRYPOINT ["/usr/local/bin/entry.sh"]
