FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /member-service .

FROM alpine:3.20
WORKDIR /app
COPY --from=build /member-service /app/member-service
RUN apk add --no-cache ca-certificates tzdata
ENV TZ=Asia/Shanghai
EXPOSE 5260
ENTRYPOINT ["/app/member-service"]
