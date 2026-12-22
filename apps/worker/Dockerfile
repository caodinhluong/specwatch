FROM mcr.microsoft.com/playwright:v1.50.0-noble
WORKDIR /app
COPY package.json tsconfig.json ./
RUN npm install
COPY src ./src
RUN npm run build
CMD ["node", "dist/index.js"]
