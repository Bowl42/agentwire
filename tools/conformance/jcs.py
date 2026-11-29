"""RFC 8785 (JCS) canonical JSON, the reference the Go implementation is checked against."""
import json
from decimal import Decimal

def number(x):
    if isinstance(x, bool):
        raise TypeError("bool is not a number")
    f = float(x)
    if f != f or f in (float("inf"), float("-inf")):
        raise ValueError("JCS has no NaN or infinity")
    if f == 0:
        return "0"
    if f < 0:
        return "-" + number(-f)
    sign, digits, exp = Decimal(repr(f)).as_tuple()
    ds = "".join(map(str, digits)).rstrip("0")
    exp += len(digits) - len(ds)
    k = len(ds)
    n = exp + k  # value = 0.d1...dk * 10^n
    if k <= n <= 21:
        return ds + "0" * (n - k)
    if 0 < n <= 21:
        return ds[:n] + "." + ds[n:]
    if -6 < n <= 0:
        return "0." + "0" * (-n) + ds
    e = n - 1
    es = ("+" if e >= 0 else "-") + str(abs(e))
    return (ds if k == 1 else ds[0] + "." + ds[1:]) + "e" + es

def string(s):
    return json.dumps(s, ensure_ascii=False)

def canonical(v):
    if v is None: return "null"
    if v is True: return "true"
    if v is False: return "false"
    if isinstance(v, (int, float)): return number(v)
    if isinstance(v, str): return string(v)
    if isinstance(v, list): return "[" + ",".join(canonical(x) for x in v) + "]"
    if isinstance(v, dict):
        keys = sorted(v, key=lambda k: k.encode("utf-16-be"))
        return "{" + ",".join(string(k) + ":" + canonical(v[k]) for k in keys) + "}"
    raise TypeError(type(v))

def _no_duplicates(pairs):
    seen = {}
    for k, v in pairs:
        if k in seen:
            raise ValueError("duplicate member name: " + k)
        seen[k] = v
    return seen

def _check_strings(v):
    if isinstance(v, str):
        try:
            v.encode("utf-8")  # an unpaired surrogate escape decodes to a lone surrogate, which has no UTF-8
        except UnicodeEncodeError:
            raise ValueError("unpaired surrogate")
    elif isinstance(v, list):
        for x in v: _check_strings(x)
    elif isinstance(v, dict):
        for k, x in v.items():
            _check_strings(k); _check_strings(x)

def canonical_raw(raw):
    """Canonicalize JSON given as bytes. Only I-JSON is accepted (RFC 7493, which RFC 8785 requires): invalid
    UTF-8, unpaired surrogates, duplicate names and anything after the value raise ValueError."""
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError:
        raise ValueError("invalid UTF-8")
    try:
        v = json.loads(text, parse_int=float, object_pairs_hook=_no_duplicates)
    except json.JSONDecodeError as e:
        raise ValueError(str(e))
    _check_strings(v)
    return canonical(v)

def canonical_text(text):
    """Canonicalize JSON text, reading numbers as doubles as the RFC does."""
    return canonical_raw(text.encode("utf-8"))

def canonical_bytes(v):
    return canonical(v).encode("utf-8")
