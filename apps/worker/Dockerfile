# The image tag, the "playwright" version in package.json and the one in package-lock.json must be the same
# release: the image ships the browser build that this exact client version drives.
FROM mcr.microsoft.com/playwright:v1.66.1-noble
WORKDIR /app
COPY package.json package-lock.json tsconfig.json ./
RUN npm ci
COPY src ./src
RUN npm run build && npm prune --omit=dev
ENV NODE_ENV=production
CMD ["node", "dist/index.js"]
