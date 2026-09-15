"""Brief, isolated browser preview backed by the real integration fixtures."""
import json
import argparse
import os
import signal
import threading

from test_session_docker import DockerSessionTests


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--role", choices=("admin", "operator"), default="operator")
    options = parser.parse_args()
    stopped = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: stopped.set())
    signal.signal(signal.SIGINT, lambda *_: stopped.set())
    try:
        DockerSessionTests.setUpClass()
        case = DockerSessionTests()
        session = case.new_session("web")
        case.request(case.with_login, f"/api/v1/sessions/{session['id']}/web", token=case.owner["accessToken"])
        case.request(case.with_login, f"/api/v1/sessions/{session['id']}", "DELETE", token=case.owner["accessToken"])
        username = "integration-admin" if options.role == "admin" else case.owner_name
        print(json.dumps({"pid": os.getpid(), "url": case.with_login + "/admin", "username": username,
                          "password": case.password, "expiresInSeconds": 300}), flush=True)
        stopped.wait(300)
    finally:
        DockerSessionTests.doClassCleanups()
