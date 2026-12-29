"""Runs a robot file with a replacement __main__ block and/or with its OpenCV windows redirected.

    launch.py (module NAME | path FILE) [--main FILE] -- program flags

Robot files are only read. A plain run does not use this script at all.
"""
import ast
import importlib
import linecache
import os
import runpy
import sys
import types

HERE = os.path.dirname(os.path.abspath(__file__))


def isMainBlock(node):
    if not isinstance(node, ast.If) or not isinstance(node.test, ast.Compare) or len(node.test.comparators) != 1:
        return False
    sides = [node.test.left, node.test.comparators[0]]
    return (isinstance(node.test.ops[0], ast.Eq)
            and any(isinstance(s, ast.Name) and s.id == "__name__" for s in sides)
            and any(isinstance(s, ast.Constant) and s.value == "__main__" for s in sides))


def replaceMain(source, replacement):
    """Returns source with its __main__ block replaced (or appended when it has none)."""
    lines = source.splitlines()
    for node in ast.parse(source).body:
        if isMainBlock(node):
            return "\n".join(lines[:node.lineno - 1] + replacement.splitlines() + lines[node.end_lineno:]) + "\n"
    return source.rstrip() + "\n\n\n" + replacement + "\n"


def runWithMain(filename, package, replacement):
    with open(filename, encoding="utf-8") as f:
        source = replaceMain(f.read(), replacement)
    shownName = filename + " [custom main]"
    linecache.cache[shownName] = (len(source), None, source.splitlines(True), shownName)
    code = compile(source, shownName, "exec")

    module = types.ModuleType("__main__")
    module.__file__ = filename
    module.__package__ = package
    if package:
        importlib.import_module(package)
    sys.modules["__main__"] = module
    exec(code, module.__dict__)


def main():
    argv = sys.argv[1:]
    split = argv.index("--")
    ours, flags = argv[:split], argv[split + 1:]
    kind, target = ours[0], ours[1]
    mainFile = ours[3] if len(ours) > 3 and ours[2] == "--main" else None

    sys.path.insert(0, HERE)
    import preview
    bridge = preview.fromEnvironment()
    if bridge:
        preview.patchCv2(bridge)
    if os.environ.get("SSC_FAKE"):
        import fakecv
        fakecv.install()
    sys.path[:] = [p for p in sys.path if os.path.abspath(p or ".") != HERE]
    sys.path.insert(0, os.getcwd() if kind == "module" else os.path.dirname(os.path.abspath(target)))

    if kind == "module":
        filename = os.path.join(os.getcwd(), *target.split(".")) + ".py"
        package = target.rpartition(".")[0]
    else:
        filename, package = os.path.abspath(target), ""
    sys.argv = [filename] + flags

    if mainFile:
        with open(mainFile, encoding="utf-8") as f:
            runWithMain(filename, package, f.read())
    elif kind == "module":
        runpy.run_module(target, run_name="__main__", alter_sys=True)
    else:
        runpy.run_path(target, run_name="__main__")


if __name__ == "__main__":
    main()
