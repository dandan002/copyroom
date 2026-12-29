-- How much each agent has stored is added up from this alone.
create index messages_stored on messages (agent_id) include (size);
