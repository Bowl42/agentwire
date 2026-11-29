# A throwaway image for the Claude Code slice: Claude Code itself, a synthetic model, and a driver.
FROM node:22-slim
RUN npm install -g @anthropic-ai/claude-code@2.1.332 && npm cache clean --force
COPY bin/fakemodel bin/driver /usr/local/bin/
COPY entry.sh /usr/local/bin/entry.sh
ENTRYPOINT ["/usr/local/bin/entry.sh"]
