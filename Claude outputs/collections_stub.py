#!/usr/bin/env python3
"""Stand-in for beimscollections, to force every booking case of the PMTGW flow.

Run:   python collections_stub.py 9099
Point: beimscollections.baseurl -> http://<this host>:9099   (mock: false)
Turn on beimscollections.status.enabled to test the lookup cases.

The reply is chosen by the PREFIX of the transaction_id (taken from net_banking_ref
= <transaction_id>-<indent_id>), case-insensitive:

  OK      every item booked (HTTP 200)
  I400    HTTP 200, every item refused status_code 400      -> refund at once
  I422    HTTP 200, every item refused status_code 422      -> refund at once
  H400    HTTP 400 for the whole call                        -> refund at once
  H422    HTTP 422 for the whole call                        -> refund at once
  I404    HTTP 200, every item 404 "policy not found"        -> 6 attempts, then refund
  H404    HTTP 404 for the whole call                        -> 6 attempts, then refund
  I409    HTTP 200, every item 409, nothing booked           -> held (lookup finds nothing)
  D409    books the items, then answers every item 409       -> lookup finds ours -> booked
  H409    HTTP 409 body with item status_code 409            -> held / reconciled
  E500    HTTP 500                                           -> retried, refund after 6 only if no transport failure
  FLAKY   first call HTTP 500, later calls OK                -> retry then booked
  LOSTOK  first call books then answers 500 (reply lost)     -> with lookup: found, booked
  PART    first item booked, the others 400                  -> PARTIAL refund (needs 2+ items)
  SLOW    waits 45s (client times out at 30s) then OK        -> transport failure
  LOOKERR status endpoint answers 500                        -> lookup error: nothing armed/refunded

Status endpoint: found=true with COMPLETED items for refs this stub booked, else found=false.
Admin:  POST /_admin/book?ref=<txn>-<indent>&amount=100   pretend the ref is already booked
        POST /_admin/reset                                forget everything
"""
import json
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

LOCK = threading.Lock()
CALLS = {}    # txn -> number of authorize calls
BOOKED = {}   # ref -> list of booked item dicts


def txn_of(ref):
    return ref.rsplit("-", 1)[0] if "-" in ref else ref


def scenario_of(txn):
    t = txn.upper()
    for key in ("LOOKERR", "FLAKY", "LOSTOK", "SLOW", "PART", "D409", "I409", "H409",
                "I400", "I422", "H400", "H422", "I404", "H404", "E500", "OK"):
        if t.startswith(key):
            return key
    return "OK"


def ok_item(i, it):
    return {
        "index": i, "success": True, "status_code": 200, "message": "ok",
        "data": {
            "collection_type": it.get("collection_type", "INITIAL"),
            "policy_number": it.get("policy_number", ""),
            "proposal_number": it.get("proposal_number", ""),
            "receipt_number": "RCPT%s%d" % (int(time.time()) % 100000, i),
            "receipt_id": 1000 + i, "transaction_id": 5000 + i,
            "transaction_ref": "TR%s%d" % (int(time.time()) % 100000, i),
            "status": "COMPLETED", "created_at": time.strftime("%Y-%m-%dT%H:%M:%S+05:30"),
        },
    }


def bad_item(i, code, text):
    # no "data" key: the client reads status_code from the item itself
    return {"index": i, "success": False, "status_code": code, "message": text, "error": {"message": text}}


def envelope(items):
    good = sum(1 for x in items if x["success"])
    return {"success": True, "status_code": 200, "message": "Successful Operation",
            "data": {"total": len(items), "success_count": good, "failure_count": len(items) - good, "items": items}}


def book(ref, items):
    BOOKED.setdefault(ref, [])
    for it in items:
        BOOKED[ref].append({
            "collection_type": it.get("collection_type", "INITIAL"),
            "policy_number": it.get("policy_number", ""),
            "total_payable": float(it.get("total_payable") or it.get("base_amount") or 0),
        })


class H(BaseHTTPRequestHandler):
    def log_message(self, fmt, *a):
        sys.stdout.write("%s %s\n" % (time.strftime("%H:%M:%S"), fmt % a))
        sys.stdout.flush()

    def send(self, code, obj):
        raw = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(n) if n else b""

    def do_GET(self):
        u = urlparse(self.path)
        if not u.path.endswith("/collections/status"):
            return self.send(404, {"success": False, "message": "not found"})
        ref = (parse_qs(u.query).get("net_banking_ref") or [""])[0]
        if scenario_of(txn_of(ref)) == "LOOKERR":
            return self.send(500, {"success": False, "message": "status lookup failed (stub LOOKERR)"})
        with LOCK:
            held = list(BOOKED.get(ref, []))
        items = [{
            "collection_type": h["collection_type"], "policy_number": h["policy_number"],
            "receipt_number": "RCPT-%d" % (i + 1), "receipt_id": 1 + i, "transaction_id": 9000 + i,
            "transaction_ref": "TR-%d" % (i + 1), "status": "COMPLETED", "total_payable": h["total_payable"],
            "created_at": time.strftime("%Y-%m-%dT%H:%M:%S+05:30"),
        } for i, h in enumerate(held)]
        self.send(200, {"success": True, "status_code": 200, "message": "Successful Operation",
                        "data": {"found": bool(held), "net_banking_ref": ref,
                                 "total_collected": sum(h["total_payable"] for h in held), "items": items}})

    def do_POST(self):
        u = urlparse(self.path)
        if u.path == "/_admin/reset":
            with LOCK:
                CALLS.clear(); BOOKED.clear()
            return self.send(200, {"ok": True})
        if u.path == "/_admin/book":
            q = parse_qs(u.query)
            ref = (q.get("ref") or [""])[0]
            amt = float((q.get("amount") or ["0"])[0])
            with LOCK:
                book(ref, [{"collection_type": "INITIAL", "total_payable": amt}])
            return self.send(200, {"ok": True, "ref": ref})
        if not u.path.endswith("/collections/authorize"):
            return self.send(404, {"success": False, "message": "not found"})
        raw = self.body()
        try:
            payload = json.loads(raw or b"[]")
        except ValueError:
            return self.send(400, {"success": False, "status_code": 400, "message": "bad json"})
        items = payload["requests"] if isinstance(payload, dict) else payload
        ref = (items[0].get("net_banking_ref") if items else "") or ""
        txn = txn_of(ref)
        sc = scenario_of(txn)
        with LOCK:
            CALLS[txn] = CALLS.get(txn, 0) + 1
            n = CALLS[txn]
        print("   authorize txn=%s scenario=%s call#%d items=%d key=%s" % (
            txn, sc, n, len(items), self.headers.get("Idempotency-Key")))

        if sc == "SLOW":
            time.sleep(45)
        if sc in ("OK", "SLOW") or (sc == "FLAKY" and n > 1) or (sc == "LOSTOK" and n > 1):
            with LOCK:
                if ref not in BOOKED:
                    book(ref, items)
            return self.send(200, envelope([ok_item(i, it) for i, it in enumerate(items)]))
        if sc == "FLAKY":
            return self.send(500, {"success": False, "status_code": 500, "message": "temporary failure (stub FLAKY)"})
        if sc == "LOSTOK":
            with LOCK:
                book(ref, items)
            return self.send(500, {"success": False, "status_code": 500, "message": "reply lost (stub LOSTOK)"})
        if sc == "I400":
            return self.send(200, envelope([bad_item(i, 400, "refused (stub I400)") for i, _ in enumerate(items)]))
        if sc == "I422":
            return self.send(200, envelope([bad_item(i, 422, "validation error (stub I422)") for i, _ in enumerate(items)]))
        if sc == "I404":
            return self.send(200, envelope([bad_item(i, 404, "Policy not found (stub I404)") for i, _ in enumerate(items)]))
        if sc == "I409":
            return self.send(200, envelope([bad_item(i, 409, "already paid or reserved (stub I409)") for i, _ in enumerate(items)]))
        if sc == "D409":
            with LOCK:
                if ref not in BOOKED:
                    book(ref, items)
            return self.send(200, envelope([bad_item(i, 409, "already paid or reserved (stub D409)") for i, _ in enumerate(items)]))
        if sc == "H400":
            return self.send(400, {"success": False, "status_code": 400, "message": "bad request (stub H400)"})
        if sc == "H422":
            return self.send(422, {"success": False, "status_code": 422, "message": "validation error (stub H422)"})
        if sc == "H404":
            return self.send(404, {"success": False, "status_code": 404, "message": "not found (stub H404)"})
        if sc == "H409":
            return self.send(409, envelope([bad_item(i, 409, "already paid or reserved (stub H409)") for i, _ in enumerate(items)]))
        if sc == "E500":
            return self.send(500, {"success": False, "status_code": 500, "message": "server error (stub E500)"})
        if sc == "PART":
            out = []
            for i, it in enumerate(items):
                out.append(ok_item(i, it) if i == 0 else bad_item(i, 400, "refused (stub PART)"))
            with LOCK:
                if ref not in BOOKED and items:
                    book(ref, items[:1])
            return self.send(200, envelope(out))
        return self.send(200, envelope([ok_item(i, it) for i, it in enumerate(items)]))


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 9099
    print("collections stub on :%d" % port)
    ThreadingHTTPServer(("0.0.0.0", port), H).serve_forever()
