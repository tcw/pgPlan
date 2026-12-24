# pg4sight

**See how your Postgres design holds up at billions of rows, before you have a single one.**

That query is fast today, with a few thousand orders in the table. What happens at two billion? Which index saves it, and what does that index cost? pg4sight lets you find out in minutes, by moving sliders instead of loading data.

![A query on 2.3 billion orders takes 75 seconds. One click adds the suggested index and it takes 4 milliseconds. Then a slider makes the whole database 112 times bigger, and that query still takes 4 milliseconds while two others get much slower.](docs/images/experiment.gif)

*One click takes "Order history" from 75 seconds to 4 milliseconds. Then the whole webshop grows to 100 terabytes, and you see which queries survive it.*

## Try it in a few minutes

You need [Docker](https://docs.docker.com/get-started/get-docker/).

```sh
git clone https://github.com/tcw/pgPlan
cd pgPlan
docker compose up --build
```

Open **http://localhost:7432** and choose **Or try it on an example webshop**. Then:

1. **Pick "Order history".** It reads all 2.3 billion orders, and takes 75 seconds.
2. **Press "Try it"** on the index that pg4sight suggests. Now it takes 4 milliseconds.
3. **Drag "Size of everything" to the right,** and watch what breaks first.

There is no account to make and nothing to set up. You can't break anything either: it's all pretend, so go wild.

## Why you'll like it

- **Know before you build.** Find the slow query while it's still a line in a file, not an incident at three in the morning.
- **Real plans, not rules of thumb.** Every execution plan comes from a real Postgres 18, the same planner you'd run in production.
- **No test data.** The example webshop is 911 GB on screen and about 60 MB on your disk.
- **Answers while you drag.** Change a size, an index, a setting or the SQL, and every query updates at once. You also notice when an index that helps one query slows down another.
- **Index advice that has been tested.** pg4sight only suggests an index after trying it on your query, and tells you how much space it takes.
- **Your data stays yours.** It runs on your computer, never reads your rows and never runs your queries.

## Bring your own database

Start in the way that suits you:

- **Connect** to a database. pg4sight reads the table definitions and sizes, through a read-only connection.
- **Open** an SQL file or a schema dump.
- **Type** or paste a few `create table` statements, and watch the tables appear.

Your design is kept in the browser between visits, and you can save it to a file to share or continue later.

## What you can explore

### Experiment with everything

Drag tables to any size. Click columns to build an index. Rewrite a query and see its execution plan change as you type, with the other ways Postgres could have run it. Below the tables you can look inside an index, and see how much of your database fits in memory.

### See who has to wait for a vacuum

Adding a column takes a moment. Adding it while someone vacuums the table by hand can stop your whole app. pg4sight shows what gets locked, for how long, and how much disk, processor and memory the vacuum uses.

![The vacuuming screen. Adding a column during a vacuum by hand makes the whole app wait 16 minutes.](docs/images/vacuuming.png)

### Look five years ahead

The report shows what you changed and what it did. Then it plans every query again for each of the next five years, so you see what goes wrong, and when. It ends with the SQL to get there, ready to copy.

![The report, with the time of every query and the size of every table for the next five years.](docs/images/report.png)

## How it works

pg4sight starts a private Postgres 18 and creates your tables in it, empty. Then it tells Postgres how big each table is and how its values are spread. Postgres believes it, and plans your queries as if all the rows were there.

## How far to trust it

- **Plans and index use** come from Postgres itself. In our tests, 20 out of 20 queries got the same plan as on real tables with up to 2 million rows. They are as good as the sizes and value spread you give.
- **Query times** are estimates for an ordinary server with an SSD. Use them to compare designs, not as a promise.
- **Vacuum times and resource use** are rough estimates that have not been measured on a real server. What locks what follows the [Postgres 18 rules](https://www.postgresql.org/docs/18/explicit-locking.html).

This is the first version. Views are left out, and a table with partitions counts as one table.

## Your data

From a connected database, pg4sight reads table definitions, row counts and summary numbers, such as how many different values a column has. It never reads rows or example values, and it does not save the address. The program only answers your own computer.

## More ways to run it

### With Docker

| To | Run |
| --- | --- |
| Use another port | `PORT=8000 docker compose up --build` |
| Stop | Press Ctrl+C |
| Remove everything | `docker compose down -v` |

- **Connecting to a database on your own computer:** type `localhost` as usual. On Linux, that database must also accept connections from Docker, because one that only listens on `localhost` can't be reached from a container.
- **The Postgres in `compose.yaml` only makes query plans.** It is emptied at every start, so don't keep anything in it.

### With Go

With [Go](https://go.dev/dl/) 1.27 or newer you don't need Docker:

```sh
go run ./cmd/pg4sight
```

It opens in your browser. The first start downloads Postgres 18 (about 15 MB), and after that it works offline. On Linux, run it as an ordinary user, because Postgres refuses to run as root.

<details>
<summary>All options</summary>

| Option | What it does |
| --- | --- |
| `-port 8000` | Uses another port |
| `-no-browser` | Does not open the browser |
| `-postgres DIR` | Uses a Postgres 18 installation you already have |
| `-server ADDRESS` | Plans with a Postgres 18 that is already running, as `compose.yaml` does. It must be empty and for this program alone, with its data folder at the same path |
| `-listen ADDRESS` | Listens on another address than `localhost` |
| `-localhost HOST` | Where to find databases on this computer, when running in a container |
| `-verbose` | Shows the messages of the local Postgres |

</details>

## Work on it

Ideas, questions and bug reports are welcome in [the issues](https://github.com/tcw/pgPlan/issues). The [specification](docs/spec.md) says what pg4sight does and why.

```sh
go test ./...
```

The tests start a local Postgres, so they can't run as root either. `go test -short ./...` leaves out the one that loads a few million rows to compare plans with real ones.

| Package | What it owns |
| --- | --- |
| `schema` | Tables, indexes and links, and reading them from SQL or a database |
| `spread` | How the values in each column are spread |
| `storage` | How much disk tables and indexes take |
| `planner` | The local Postgres, its plans, the time estimates and index suggestions |
| `vacuum` | The cost of a vacuum and what waits for it |
| `design` | The design being changed, what the changes do, the pictures and the report |
| `web` | The screens |

## License

[MIT](LICENSE)
