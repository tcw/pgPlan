# Specification, first version

pg4sight lets you experiment with a Postgres design before you build it: change sizes, indexes, queries and vacuuming, and see at once what gets faster, slower or locked.

## What it does

| Screen | What you do | What you see |
| --- | --- | --- |
| Start | Connect to a database, open a file, type SQL, or open the webshop example | Your tables, drawn with their links |
| Experiment | Change row counts, overall size, indexes, server settings, the schema and the queries | Every query's time, its execution plan, the indexes it uses and the other ways Postgres could run it |
| Vacuuming | Choose a table, a kind of vacuum, its settings and a command that someone runs partway through | What has to wait and for how long, and the disk, processor and memory it uses |
| Report | Read it, copy the SQL or save it | What you changed, what it did to each query, the next five years, how vacuuming behaves and the SQL to get there |

- All changes are measured against a starting point. You can make the current design the new starting point.
- Experimenting is not tied to years. Sizes are set directly, per table or for everything at once.
- pg4sight suggests an index only after testing it on the query in question.
- The design is kept in the browser between visits, and can be saved to a file and opened again.

## Indexes and memory, drawn

The Experiment screen draws two things below the tables. Both change as you move a slider, add an index or edit the query.

- **Inside the index:** the levels of the index from the root down to the leaves, with the number of pages in each. It marks what the open query reads, and whether the rows it then fetches lie together or are spread over the table. You can open any index.
- **Memory:** how much of the database fits in the server's memory, and how much of what the query reads has to come from disk. Every sort and lookup table in the query is shown against the memory it may use, with a warning when it spills to disk.

## Years in the report

The report shows the design today and one to five years ahead.

- **For each year:** the size of every table and the time of every query, planned again by Postgres at that size.
- **What happens when:** the year a query passes one second, Postgres changes its plan, autovacuum can't keep up, the database outgrows the memory or a table reaches the 32 TB limit.
- **Growth:** each table gains a fixed number of rows a year. The first guess is its current rows divided by the years of history, and you can change it in the report.

## Where the answers come from

Query plans come from a real Postgres 18 that pg4sight runs on your computer. Its tables are empty, but Postgres is told how big they are and how the values are spread. With `compose.yaml` it runs in a container of its own, next to the program.

| Answer | Source | How far to trust it |
| --- | --- | --- |
| Execution plan, cost, index use | Postgres 18 | The same planner as in production, but only as good as the sizes and value spread it is given |
| Table and index sizes | Calculated from column types and row counts | Close for tables, rougher for indexes |
| Query times | Estimated from the plan's cost and the server memory | Use them to compare, not to promise |
| What locks what | The [Postgres 18 lock rules](https://www.postgresql.org/docs/18/explicit-locking.html) | Exact rules, simplified timing |
| Vacuum time and resource use | Estimated from the [Postgres 18 defaults](https://www.postgresql.org/docs/18/runtime-config-vacuum.html) and a disk that handles 2 GB a second | Rough, not yet measured on a real server |

The screens always say when a number is an estimate.

## Safety

- From a connected database pg4sight reads table definitions, row counts and summary numbers, such as how many different values a column has. It never reads rows or example values.
- The connection is read-only and is closed as soon as the schema is read. The connection address is never saved.
- Your queries are planned, never run.
- pg4sight only answers your own computer, and other websites in your browser can't use it.
- SQL you open or type runs in the empty local Postgres, as a user without administrator rights.

## Left out of the first version

- Measured query times on generated data
- Many users at once: connections and queries that block each other
- Reading queries from a running database
- Views, partitions and extensions. A table with partitions is treated as one table, and the rest is skipped with a note.
- Shared use over a network, and user accounts

## Done when

1. The webshop example gives sensible plans on all six queries, from first screen to saved report.
2. Plans on empty tables match plans on real rows for a set of test queries.
3. A schema read from a real database gives the same tables, links and indexes as the original.
4. Changing a slider updates every query in well under a second for the webshop.
5. One command builds it and one command tests it on a fresh copy.
