"""Pure import-graph analysis for the Python structure audit."""
from __future__ import annotations

import ast


def resolve_imports(mod: str, tree: ast.Module, known: set[str]) -> set[str]:
    """Internal module names this module imports."""
    targets: set[str] = set()

    def consider(candidate: str) -> None:
        if candidate and candidate != mod and candidate in known:
            targets.add(candidate)

    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                parts = alias.name.split(".")
                for i in range(1, len(parts) + 1):
                    consider(".".join(parts[:i]))
            continue
        if not isinstance(node, ast.ImportFrom):
            continue

        base = node.module or ""
        if node.level:
            pkg = mod.rsplit(".", 1)[0] if "." in mod else ""
            pkg_parts = pkg.split(".") if pkg else []
            up = node.level - 1
            if up and up <= len(pkg_parts):
                pkg_parts = pkg_parts[: len(pkg_parts) - up]
            base = ".".join([*pkg_parts, base]) if base else ".".join(pkg_parts)
        consider(base)
        for alias in node.names:
            if alias.name != "*":
                consider(f"{base}.{alias.name}" if base else alias.name)
    return targets


def find_cycles(graph: dict[str, set[str]]) -> list[list[str]]:
    """Tarjan-style SCC detection; every SCC of size > 1 is a cycle cluster."""
    index: dict[str, int] = {}
    low: dict[str, int] = {}
    on_stack: dict[str, bool] = {}
    stack: list[str] = []
    result: list[list[str]] = []
    counter = [0]

    def strongconnect(node: str) -> None:
        index[node] = low[node] = counter[0]
        counter[0] += 1
        stack.append(node)
        on_stack[node] = True
        for nxt in sorted(graph.get(node, ())):
            if nxt not in index:
                strongconnect(nxt)
                low[node] = min(low[node], low[nxt])
            elif on_stack.get(nxt):
                low[node] = min(low[node], index[nxt])
        if low[node] == index[node]:
            component: list[str] = []
            while True:
                w = stack.pop()
                on_stack[w] = False
                component.append(w)
                if w == node:
                    break
            if len(component) > 1:
                result.append(sorted(component))

    for node in sorted(graph):
        if node not in index:
            strongconnect(node)
    return sorted(result)
