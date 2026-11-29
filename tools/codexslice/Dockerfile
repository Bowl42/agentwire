# A throwaway image for the Codex slice: the Codex CLI itself, a synthetic model, and a driver.
FROM node:22-slim
RUN npm install -g @openai/codex@0.172.0 && npm cache clean --force
COPY bin/fakemodel bin/driver /usr/local/bin/
COPY entry.sh /usr/local/bin/entry.sh
ENTRYPOINT ["/usr/local/bin/entry.sh"]
