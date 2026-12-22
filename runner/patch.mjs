export function validatePatchPaths(patch) {
  const files = [];
  const check = (raw, prefixes) => {
    if (!raw || raw.includes("\0") || raw.startsWith('"')) {
      throw new Error("Patch contains an unsupported or unsafe file path");
    }
    const prefix = prefixes.find(p => raw.startsWith(p));
    if (!prefix) {
      throw new Error("Patch path is outside the isolated workspace prefix");
    }
    const rel = raw.slice(prefix.length);
    const parts = rel.split("/");
    if (!rel || parts.some(part => !part || part === "." || part === ".." || part === ".git")) {
      throw new Error("Patch contains an invalid relative path");
    }
    if (!files.includes(rel) && files.length < 300) files.push(rel);
  };
  let oldRemaining = 0;
  let newRemaining = 0;
  let inBinary = false;
  for (const line of patch.split("\n")) {
    if (inBinary) {
      if (!line.startsWith("diff --git ")) continue;
      inBinary = false;
    }
    if (oldRemaining > 0 || newRemaining > 0) {
      if (line.startsWith("-")) {
        oldRemaining = Math.max(0, oldRemaining - 1);
      } else if (line.startsWith("+")) {
        newRemaining = Math.max(0, newRemaining - 1);
      } else if (line.startsWith(" ") || line === "") {
        oldRemaining = Math.max(0, oldRemaining - 1);
        newRemaining = Math.max(0, newRemaining - 1);
      }
      continue;
    }
    const hunk = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(line);
    if (hunk) {
      oldRemaining = hunk[2] === undefined ? 1 : Number(hunk[2]);
      newRemaining = hunk[4] === undefined ? 1 : Number(hunk[4]);
      continue;
    }
    if (line === "GIT binary patch") {
      inBinary = true;
      continue;
    }
    if (line.startsWith("diff --git ")) {
      const rest = line.slice("diff --git ".length);
      const mid = rest.indexOf(" b/");
      if (mid <= 0) throw new Error("Unsupported diff header");
      check(rest.slice(0, mid), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
      check(rest.slice(mid + 1), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    } else if (line.startsWith("--- ") && line !== "--- /dev/null") {
      check(line.slice(4).replace(/\t$/, ""), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
    } else if (line.startsWith("+++ ") && line !== "+++ /dev/null") {
      check(line.slice(4).replace(/\t$/, ""), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    } else if (line.startsWith("rename from ") || line.startsWith("copy from ")) {
      check("a/" + line.slice(line.indexOf("from ") + 5), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
    } else if (line.startsWith("rename to ") || line.startsWith("copy to ")) {
      check("b/" + line.slice(line.indexOf("to ") + 3), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    }
  }
  if (files.length === 0) {
    throw new Error("Patch contains no changed files");
  }
  return files;
}
