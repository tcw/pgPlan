create table customers (
  id bigint primary key,
  email text not null unique,
  country text not null,
  created_at timestamptz not null
);

create table orders (
  id bigint primary key,
  customer_id bigint not null references customers,
  status text not null,
  total numeric(12,2) not null,
  created_at timestamptz not null
);

create table order_items (
  id bigint primary key,
  order_id bigint not null references orders,
  sku text not null,
  quantity int not null
);

create index on orders (created_at);
