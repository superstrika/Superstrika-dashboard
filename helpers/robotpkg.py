"""Imports single files of the robot package without running its __init__.py files.

robot/components/__init__.py imports every component, which loads ultralytics and torch. That takes
many seconds and a lot of memory on the Pi, far too much for turning one motor. robot/__init__.py
also parses the command line, which would reject ours.
"""
import importlib
import os
import sys
import types


def prepare(project, package):
    sys.path.insert(0, project)
    for name in (package, package + ".components"):
        module = types.ModuleType(name)
        module.__path__ = [os.path.join(project, *name.split("."))]
        module.__package__ = name
        sys.modules[name] = module
    sys.modules[package].components = sys.modules[package + ".components"]


def component(package, name):
    return importlib.import_module(f"{package}.components.{name}")
