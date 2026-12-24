FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /pg4sight ./cmd/pg4sight

FROM gcr.io/distroless/static-debian12
COPY --from=build /pg4sight /pg4sight
# The user that owns the files of the postgres image. pg4sight has to reach
# them to make empty tables look big.
USER 999:999
ENTRYPOINT ["/pg4sight"]
