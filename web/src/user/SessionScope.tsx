// SPDX-License-Identifier: GPL-2.0-or-later
import { useState } from "react";
import { Button, Select } from "../ui/ui";
import { RepoPicker, type RepoChoice } from "./RepoPicker";

/** Which sessions' commands are given a credential. */
export interface Scope {
  every_session: boolean;
  repos: string[]; // "github:owner/name"
}

export const noScope: Scope = { every_session: false, repos: [] };

const repoName = (r: string) => r.slice(r.indexOf(":") + 1);

/** The choice in a few words. A git service is always given to sessions on its own repositories. */
export function scopeText(s: Scope, git = false): string {
  if (s.every_session) return "Every session";
  if (git) return "Sessions on its repositories";
  if (s.repos.length === 0) return "No session yet";
  if (s.repos.length === 1) return `Sessions on ${repoName(s.repos[0]!)}`;
  return `Sessions on ${s.repos.length} repositories`;
}

/** Choose the sessions: every one, or those on chosen repositories. */
export function SessionScope({
  value,
  onChange,
  git = false,
}: {
  value: Scope;
  onChange: (s: Scope) => void;
  git?: boolean;
}) {
  const [repo, setRepo] = useState<RepoChoice | null>(null);
  const key = repo?.full_name ? `${repo.kind}:${repo.full_name.toLowerCase()}` : "";
  return (
    <div className="stack">
      <Select
        label="Sessions that get it"
        value={value.every_session ? "every" : "chosen"}
        onChange={(e) => onChange({ ...value, every_session: e.target.value === "every" })}
        options={[
          {
            value: "chosen",
            label: git
              ? "Only sessions on its repositories"
              : "Only sessions on chosen repositories",
          },
          { value: "every", label: "Every session" },
        ]}
      />
      {value.every_session ? (
        <p className="muted">
          Code in any repository you open can read it, for example a build script or a package it
          installs.
        </p>
      ) : (
        !git && (
          <>
            {value.repos.length === 0 ? (
              <p className="muted">No repository is chosen yet, so no session gets it.</p>
            ) : (
              <ul className="list-rows" aria-label="Chosen repositories">
                {value.repos.map((r) => (
                  <li key={r}>
                    <code className="grow">{repoName(r)}</code>
                    <Button
                      type="button"
                      variant="ghost"
                      aria-label={`Remove ${repoName(r)}`}
                      onClick={() =>
                        onChange({ ...value, repos: value.repos.filter((x) => x !== r) })
                      }
                    >
                      Remove
                    </Button>
                  </li>
                ))}
              </ul>
            )}
            <RepoPicker
              onChange={setRepo}
              allowCreate={false}
              legend="Add a repository"
              noneLabel="Choose a git provider"
              note={false}
              autoSelect
            />
            <div>
              <Button
                type="button"
                disabled={!key || value.repos.includes(key)}
                onClick={() => onChange({ ...value, repos: [...value.repos, key] })}
              >
                Add repository
              </Button>
            </div>
          </>
        )
      )}
    </div>
  );
}
