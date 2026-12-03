DELETE FROM agent_memory_grants g WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id=g.owner);

ALTER TABLE agent_memory_grants
 ADD CONSTRAINT agent_memory_grants_owner_fkey FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE;
