FROM node:26.15.1-alpine3.25
WORKDIR /app
COPY package.json server.js ./
USER node
EXPOSE 8080
CMD ["node", "--use-env-proxy", "server.js"]
