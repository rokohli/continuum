CREATE TABLE task_dependencies (
 owner uuid NOT NULL, task uuid NOT NULL, dependency uuid NOT NULL,
 PRIMARY KEY(owner,task,dependency), CHECK(task<>dependency),
 FOREIGN KEY(owner,task) REFERENCES tasks(owner,id) ON DELETE CASCADE,
 FOREIGN KEY(owner,dependency) REFERENCES tasks(owner,id) ON DELETE CASCADE
);
