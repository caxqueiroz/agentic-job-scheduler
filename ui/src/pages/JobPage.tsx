import { useMemo } from "react";
import { Link, useParams, useSearchParams } from "react-router";

import { ErrorBox, Facts, Loading, Section } from "../components";
import { formatTime } from "../format";
import { GraphView } from "../GraphView";
import { useClients } from "../useSession";
import { graphOf, parseSpec, scheduleOf } from "../spec";
import { useQuery } from "../useQuery";
import { RunsTable } from "./RunsTable";

export function JobPage() {
  const name = useParams().name ?? "";
  const [params, setParams] = useSearchParams();
  const { jobs, runs } = useClients();

  const versions = useQuery(`versions:${name}`, () => jobs.listJobVersions({ jobName: name, pageSize: 50 }));
  const wanted = Number(params.get("version") ?? "0") || 0;
  const version = useQuery(`version:${name}:${wanted}`, () => jobs.getJobVersion({ jobName: name, version: wanted }));
  const recent = useQuery(`recent:${name}`, () => runs.listRuns({ jobName: name, pageSize: 10 }), {
    pollMs: () => 5000,
  });

  const v = version.data?.version;
  const spec = useMemo(() => parseSpec(version.data?.version?.spec), [version.data]);
  const graph = useMemo(() => (spec ? graphOf(spec) : null), [spec]);
  const schedule = scheduleOf(spec);

  return (
    <>
      <p className="crumbs">
        <Link to="/jobs">Jobs</Link> /
      </p>
      <h1>{name}</h1>
      {spec?.description && <p>{spec.description}</p>}
      <ErrorBox message={versions.error ?? version.error} />

      <div className="grid">
        <Section title="Versions">
          <Loading show={versions.loading && !versions.data} />
          <ul className="versions">
            {versions.data?.versions.map((ver) => (
              <li key={ver.version}>
                <button
                  type="button"
                  className={ver.version === v?.version ? "link active" : "link"}
                  aria-current={ver.version === v?.version ? "true" : undefined}
                  onClick={() => setParams({ version: String(ver.version) })}
                >
                  v{ver.version}
                </button>{" "}
                <span className="muted">{formatTime(ver.createdAt)}</span>
              </li>
            ))}
          </ul>
        </Section>

        <Section title={v ? `Version ${v.version}` : "Version"}>
          <Loading show={version.loading && !v} />
          {v && (
            <Facts
              items={[
                ["Schedule", schedule ?? "manual"],
                ["Code", <span className="mono">{v.codeRef}</span>],
                ["Spec digest", <span className="mono">{v.specDigest.slice(0, 16)}</span>],
                ["Deployed", formatTime(v.createdAt)],
              ]}
            />
          )}
        </Section>
      </div>

      <Section title="Graph">
        {v && !spec && <p className="muted">The graph is unavailable: this version's spec could not be read.</p>}
        {graph && <GraphView graph={graph} />}
      </Section>

      <Section title="Recent runs">
        <ErrorBox message={recent.error} />
        {recent.data && <RunsTable runs={recent.data.runs} nowMs={Date.now()} showJob={false} />}
        <p>
          <Link to={`/runs?job=${encodeURIComponent(name)}`}>All runs of {name}</Link>
        </p>
      </Section>
    </>
  );
}
