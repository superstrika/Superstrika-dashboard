"""Describes the robot files without running them: flags, __main__ blocks and pin constants.

    inspect_module.py PROJECT_DIR MODULE_DIR MAIN_FILE      -> JSON on stdout
"""
import ast
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from launch import isMainBlock

SKIP = {"__pycache__", "venv", ".venv", ".git", "node_modules"}


def literal(node, source):
    if node is None:
        return None
    try:
        value = ast.literal_eval(node)
        return list(value) if isinstance(value, (tuple, set)) else value
    except (ValueError, TypeError, SyntaxError):
        return ast.get_source_segment(source, node)


def findFlags(tree, source):
    flags = []
    for node in ast.walk(tree):
        if not (isinstance(node, ast.Call) and isinstance(node.func, ast.Attribute)
                and node.func.attr == "add_argument"):
            continue
        names = [a.value for a in node.args if isinstance(a, ast.Constant) and isinstance(a.value, str)]
        if not names:
            continue
        options = {k.arg: literal(k.value, source) for k in node.keywords if k.arg}
        flags.append({
            "names": names,
            "flag": next((n for n in names if n.startswith("--")), names[0]),
            "positional": not names[0].startswith("-"),
            "type": options.get("type") or "str",
            "action": options.get("action") or "",
            "default": options.get("default"),
            "help": options.get("help") or "",
            "nargs": options.get("nargs"),
            "choices": options.get("choices") if isinstance(options.get("choices"), list) else None,
            "metavar": options.get("metavar"),
            "required": bool(options.get("required")),
        })
    return flags


def importsPackage(tree, package):
    for node in ast.walk(tree):
        if isinstance(node, ast.Import) and any(a.name.split(".")[0] == package for a in node.names):
            return True
        if isinstance(node, ast.ImportFrom) and (node.level > 0 or (node.module or "").split(".")[0] == package):
            return True
    return False


def acceptedBy(flag, packageFlags):
    """Would the package's own parser accept this flag? argparse also takes unique prefixes."""
    names = [n for f in packageFlags for n in f["names"]]
    return flag in names or sum(n.startswith(flag) for n in names) == 1


def describe(path, project, moduleDir, packageFlags):
    with open(path, encoding="utf-8", errors="replace") as f:
        source = f.read()
    relative = os.path.relpath(path, project).replace(os.sep, "/")
    info = {"path": relative, "hasMain": False, "main": "", "flags": [], "how": "path", "target": relative,
            "showsWindow": "imshow(" in source, "error": ""}
    try:
        tree = ast.parse(source)
    except SyntaxError as e:
        info["error"] = f"Syntax error on line {e.lineno}: {e.msg}"
        return info

    for node in tree.body:
        if isMainBlock(node):
            info["hasMain"] = True
            info["main"] = "\n".join(source.splitlines()[node.lineno - 1:node.end_lineno])

    package = os.path.basename(moduleDir)
    usesPackage = importsPackage(tree, package)
    flags = findFlags(tree, source)
    insideModule = os.path.abspath(path).startswith(os.path.abspath(moduleDir) + os.sep)
    if usesPackage:
        if insideModule:
            info["how"] = "module"
            info["target"] = relative[:-3].replace("/", ".")
        for flag in flags:
            flag["rejected"] = not flag["positional"] and not acceptedBy(flag["flag"], packageFlags)
        known = {f["flag"] for f in flags}
        flags += [dict(f, shared=True) for f in packageFlags if f["flag"] not in known]
        info["showsWindow"] = info["showsWindow"] or any(f["flag"] == "--showLiveFeed" for f in flags)
    info["flags"] = flags
    return info


def constants(moduleDir):
    """Simple values from consts/data.py (pins, angles, log path)."""
    values = {}
    try:
        with open(os.path.join(moduleDir, "consts", "data.py"), encoding="utf-8") as f:
            tree = ast.parse(f.read())
    except (OSError, SyntaxError):
        return values
    for node in tree.body:
        target = node.target if isinstance(node, ast.AnnAssign) else \
            node.targets[0] if isinstance(node, ast.Assign) and len(node.targets) == 1 else None
        if isinstance(target, ast.Name) and node.value is not None:
            try:
                value = ast.literal_eval(node.value)
            except ValueError:
                continue
            values[target.id] = list(value) if isinstance(value, tuple) else value
    return values


def main():
    project, moduleDir, mainFile = (os.path.abspath(p) for p in sys.argv[1:4])
    packageFlags = []
    initFile = os.path.join(moduleDir, "__init__.py")
    if os.path.exists(initFile):
        with open(initFile, encoding="utf-8") as f:
            source = f.read()
        try:
            packageFlags = findFlags(ast.parse(source), source)
        except SyntaxError:
            pass

    files = []
    if os.path.isfile(mainFile):
        files.append(describe(mainFile, project, moduleDir, packageFlags))
    for folder, folders, names in os.walk(moduleDir):
        folders[:] = sorted(f for f in folders if f not in SKIP and not f.startswith("."))
        for name in sorted(names):
            path = os.path.join(folder, name)
            if name.endswith(".py") and path != mainFile:
                files.append(describe(path, project, moduleDir, packageFlags))
    json.dump({"files": files, "constants": constants(moduleDir)}, sys.stdout)


if __name__ == "__main__":
    main()
