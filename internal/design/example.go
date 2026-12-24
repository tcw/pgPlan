package design

import _ "embed"

// ExampleScript is the schema of the webshop example.
//
//go:embed webshop.sql
var ExampleScript string

// Webshop fills in the example's sizes, spread and queries.
func Webshop(d Design) Design {
	d.Name = "webshop"
	set := d.Now
	set.Server.MemoryGB = 128
	size := func(key string, rows, changes float64, distinct map[string]float64) {
		t := set.Tables[key]
		t.Rows, t.Changes, t.Distinct = rows, changes, distinct
		set.Tables[key] = t
	}
	size("customers", 55e6, 1e5, nil)
	size("orders", 2.3e9, 1.7e7, nil)
	size("order_items", 6.9e9, 1e4, map[string]float64{"sku": 50_000})
	set.Queries = []Query{
		{Name: "Recent orders", SQL: "select * from orders\nwhere created_at > now() - interval '7 days'\norder by created_at desc\nlimit 50;"},
		{Name: "Order history", SQL: "select * from orders\nwhere customer_id = $1\norder by created_at desc;"},
		{Name: "Items in an order", SQL: "select * from order_items\nwhere order_id = $1;"},
		{Name: "Monthly revenue", SQL: "select c.country, sum(o.total)\nfrom orders o\njoin customers c on c.id = o.customer_id\nwhere o.created_at >= now() - interval '1 month'\ngroup by c.country\norder by 2 desc;"},
		{Name: "Status changes", SQL: "update orders set status = $2\nwhere id = $1;"},
		{Name: "New orders", SQL: "insert into orders\nvalues ($1, $2, $3, $4, $5);"},
	}
	d.Start, d.Now = set, set
	return d
}
