"""Generate byte-exact, public synthetic examples using the real isolated worker."""

import asyncio
import json
from releasetracker.notifiers import templates as t


async def main():
    rows = []

    async def case(name, source, data, field="body"):
        item = {"name": name, "source": source, "data": data, "field": field}
        try:
            (result,) = await t.render_many(
                {"title": "Title", "body": "Body", field: source}, [data]
            )
            item["want"] = result[field]
        except t.TemplateRenderError as exc:
            item["rejected"] = True
            item["error"] = str(exc)
        rows.append(item)

    template = t.builtin()
    for lang in ("en", "zh"):
        for event in ("new_release", "executor_health_check_result"):
            data = t.context_for(
                event, t.sample_payload(event), lang, template, tz_name="UTC"
            )
            for field in ("title", "body"):
                await case(f"{event}/{lang}/{field}", template[field], data, field)
    for name, src, ctx in [
        (
            "whitespace-macro",
            "{% macro greet(x) -%}\n {{ x | upper }} \n{%- endmacro %}\n  {{ greet(name) }}",
            {"name": "示例"},
        ),
        (
            "filters",
            '{{ value|trim|lower|replace("a", "b")|upper }} {{ names|join("+") }} {{ names|length }} {{ value|default("empty") }} {{ html|escape }}',
            {"value": " A ", "names": ["一", "二"], "html": '<a>"'},
        ),
        ("undefined", "{{ missing }}", {}),
        ("unknown-filter", "{{ word|capitalize }}", {"word": "a"}),
        ("external-template", '{% include "absent" %}', {}),
        ("restricted-operator", "{{ 2 * 3 }}", {}),
        ("restricted-power", "{{ 2 ** 3 }}", {}),
        ("literal-stars", "**notice** {{ '*' }} {# * #}", {}),
        ("over-title", "{{ value }}", {"value": "长" * 171}),
    ]:
        await case(name, src, ctx, "title" if name == "over-title" else "body")
    print(json.dumps(rows, ensure_ascii=False, sort_keys=True, indent=2))


asyncio.run(main())
