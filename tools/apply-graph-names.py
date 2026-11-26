#!/usr/bin/env python3
"""Pone nombres humanos a las comunidades del grafo y reescribe el reporte.

`graphify cluster-only --no-label` re-clusteriza y borra los nombres, así que
este script es el paso que va después: lee tools/graph-community-names.json,
verifica que cada cluster siga siendo el mismo (nodo dominante + cantidad) y
aplica el nombre en graph.json y en GRAPH_REPORT.md.

Uso: python3 tools/apply-graph-names.py [docs/graph/graphify-out]
"""

import collections
import json
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
NAMES = ROOT / "tools" / "graph-community-names.json"


def main() -> int:
    out = pathlib.Path(sys.argv[1]) if len(sys.argv) > 1 else ROOT / "docs" / "graph" / "graphify-out"
    graph_path = out / "graph.json"
    report_path = out / "GRAPH_REPORT.md"
    if not graph_path.exists():
        print(f"falta {graph_path}: generá el grafo primero")
        return 1

    graph = json.loads(graph_path.read_text())
    mapping = json.loads(NAMES.read_text())["communities"]

    degree = collections.Counter()
    for link in graph["links"]:
        degree[link["source"]] += 1
        degree[link["target"]] += 1

    clusters = collections.defaultdict(list)
    for node in graph["nodes"]:
        clusters[str(node["community"])].append(node)

    applied, skipped = 0, []
    labels = {}
    for cid, nodes in clusters.items():
        nodes.sort(key=lambda n: -degree[n["id"]])
        want = mapping.get(cid)
        if want is None:
            skipped.append(f"C{cid}: sin nombre en el JSON")
            labels[cid] = nodes[0]["community_name"]
            continue
        top, n = nodes[0]["label"], len(nodes)
        if want["top"] != top or want["n"] != n:
            skipped.append(f"C{cid}: la huella cambió (top {top!r} n={n}, se esperaba {want['top']!r} n={want['n']})")
            labels[cid] = nodes[0]["community_name"]
            continue
        labels[cid] = want["name"]
        for node in nodes:
            node["community_name"] = want["name"]
        applied += 1

    graph_path.write_text(json.dumps(graph, ensure_ascii=False))

    if report_path.exists():
        lines = report_path.read_text().splitlines()
        hubs, heading = [], None
        for i, line in enumerate(lines):
            if line.startswith("### Community "):
                heading = line.split(" - ")[0][4:]
                cid = heading.split()[1]
                if cid in labels:
                    lines[i] = f'### Community {cid} - "{labels[cid]}"'
            elif line.startswith("## Community Hubs"):
                hubs = True
            elif hubs is True and line.startswith("- "):
                continue
        # La lista de hubs conserva el orden de las comunidades.
        out_lines, hub_pending = [], False
        for line in lines:
            if line.startswith("## Community Hubs"):
                hub_pending = True
                out_lines.append(line)
                continue
            if hub_pending:
                if line.startswith("- "):
                    continue
                ordered = [labels[str(c)] for c in range(len(labels)) if str(c) in labels]
                out_lines.extend(f"- {name}" for name in ordered)
                hub_pending = False
            out_lines.append(line)
        report_path.write_text("\n".join(out_lines) + "\n")

    print(f"nombres aplicados: {applied}/{len(clusters)}")
    for s in skipped:
        print("  sin aplicar:", s)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
