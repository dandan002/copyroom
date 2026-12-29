-- The DNS records a service that receives mail for a domain asks for. Empty when mail comes straight to this server.
alter table domains add column service_records jsonb not null default '[]';

-- Mail that service has, from when it's first seen there. next_try is empty once it's dealt with.
create table pickups (
  id text primary key,
  arrived_at timestamptz not null,
  tries int not null default 0,
  next_try timestamptz default now()
);
create index pickups_waiting on pickups (next_try) where next_try is not null;
