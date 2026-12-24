# pg4sight

A tool for planning the design of a Postgres database. Change table sizes, indexes, queries and vacuuming, and see at once what gets faster, slower or locked, before you build anything.

The query plans come from a real Postgres 18 that runs on your computer. Its tables are empty, but its planner is told how big they are, so it can plan for billions of rows without loading any.

## Run it with Docker

```sh
docker compose up --build
```

Then open http://localhost:7432. This builds the program as `pg4sight` and starts it with a Postgres 18 of its own. Press Ctrl+C to stop, and run `docker compose down -v` to remove everything. To use another port, start it with `PORT=8000 docker compose up --build`.

- **The Postgres in `compose.yaml` only makes query plans.** It is emptied at every start, so don't keep anything in it.
- **To connect to a database on your own computer**, type `localhost` as usual. On Linux that database must also accept connections from Docker, because one that only listens on `localhost` can't be reached from a container.

## Run it with Go

You need [Go](https://go.dev/dl/) 1.27 or newer.

```sh
go run ./cmd/pg4sight
```

It opens in your browser at http://localhost:7432. The first start downloads Postgres 18 (about 15 MB). After that it works offline. On Linux, run it as an ordinary user, because Postgres refuses to run as root.

| Option | What it does |
| --- | --- |
| `-port 8000` | Uses another port |
| `-no-browser` | Does not open the browser |
| `-postgres DIR` | Uses a Postgres 18 installation you already have |
| `-server ADDRESS` | Plans with a Postgres 18 that is already running, as `compose.yaml` does. It must be empty and for this program alone, with its data folder at the same path |
| `-listen ADDRESS` | Listens on another address than `localhost` |
| `-localhost HOST` | Where to find databases on this computer, when running in a container |
| `-verbose` | Shows the messages of the local Postgres |

## What you can do

- **Start** by connecting to a database, opening an SQL file or typing SQL. There is also an example webshop.
- **Experiment** with sizes, indexes, queries and server settings. You see each execution plan, the other ways to run the query, the inside of the indexes and what fits in memory.
- **Vacuuming** shows what has to wait for a vacuum, and the disk, processor and memory it uses.
- **Report** collects what you changed, what it did, the next five years and the SQL to get there.

## How far to trust it

- **Plans, costs and index use** come from Postgres. They are as good as the sizes and value spread they are given.
- **Times** are estimated from the plan, for an ordinary server with an SSD. Use them to compare designs, not as a promise.
- **Vacuum times and resource use** are rough estimates that have not been measured on a real server. The lock rules are those of [Postgres 18](https://www.postgresql.org/docs/18/explicit-locking.html).

## Your data

pg4sight reads table definitions, row counts and summary numbers from a connected database, through a read-only connection. It never reads rows or example values, and does not save the address. Your queries are planned, never run. The program only answers your own computer.

## Work on it

```sh
go test ./...
```

The tests start the same local Postgres, so they can't run as root either. `go test -short ./...` leaves out the one that loads a few million rows to compare plans with real ones.

The [specification](docs/spec.md) says what it does and why. The name is set in one place, `cmd/pg4sight/main.go`.

| Package | What it owns |
| --- | --- |
| `schema` | Tables, indexes and links, and reading them from SQL or a database |
| `spread` | How the values in each column are spread |
| `storage` | How much disk tables and indexes take |
| `planner` | The local Postgres, its plans, the time estimates and index suggestions |
| `vacuum` | The cost of a vacuum and what waits for it |
| `design` | The design being changed, what the changes do, the pictures and the report |
| `web` | The screens |
