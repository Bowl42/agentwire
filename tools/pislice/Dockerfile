# A throwaway image for the pi slice: pi itself, a synthetic model, a synthetic extension and a driver.
FROM node:22-slim
RUN npm install -g @earendil-works/pi-coding-agent@1.6.1 && npm cache clean --force
COPY bin/fakemodel bin/driver /usr/local/bin/
COPY extension/slice.ts /opt/slice/slice.ts
COPY entry.sh /usr/local/bin/entry.sh
ENTRYPOINT ["/usr/local/bin/entry.sh"]
