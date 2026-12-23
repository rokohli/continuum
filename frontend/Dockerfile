FROM node:24-alpine AS build
WORKDIR /app
COPY package*.json ./
RUN npm ci
COPY . .
ARG CONTINUUM_REVISION=dev
ENV API_INTERNAL=http://api:8080 NEXT_TELEMETRY_DISABLED=1 NEXT_PUBLIC_APP_REVISION=${CONTINUUM_REVISION}
RUN npm run build
FROM node:24-alpine
WORKDIR /app
COPY --from=build /app/.next/standalone ./
COPY --from=build /app/.next/static ./.next/static
ARG CONTINUUM_REVISION=dev
ENV HOSTNAME=0.0.0.0 NEXT_TELEMETRY_DISABLED=1 NEXT_PUBLIC_APP_REVISION=${CONTINUUM_REVISION}
USER node
CMD ["node","server.js"]
