import copy
import json
import sys


catalog = json.load(sys.stdin)
antigravity = catalog["antigravity"]
by_id = {model["id"]: model for model in antigravity}
for family, template_effort in (
    ("gemini-4-neon", "xhigh"),
    ("gemini-4-hydrogen", "xhigh"),
    ("gemini-4-carbon", "high"),
    ("gemini-4-argon", "high"),
    ("gemini-3.8-flash", "high"),
):
    template = by_id[family + "-" + template_effort]
    for effort in ("low", "medium", "high"):
        model_id = family + "-" + effort
        if model_id in by_id:
            continue
        model = copy.deepcopy(template)
        model["id"] = model_id
        model["name"] = model_id
        model["description"] = f'{template["display_name"]} ({effort.capitalize()})'
        antigravity.append(model)

json.dump(catalog, sys.stdout, ensure_ascii=False, indent=2)
sys.stdout.write("\n")
