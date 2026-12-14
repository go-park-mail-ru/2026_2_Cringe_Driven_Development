#!/usr/bin/env python3
"""Сгенерируйте JSON-методы для DTO из HTTP-контрактов."""
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
TYPES = re.compile(r"^type (\w+) (.+)$", re.M)


def preserve_explicit_null(generated):
    """Передайте null пользовательскому UnmarshalJSON, как в encoding/json."""
    pattern = (
        r"(?m)^(?P<indent>\t+)if in\.IsNull\(\) \{\n"
        r"(?P=indent)\tin\.Skip\(\)\n"
        r"(?P=indent)\} else \{\n"
        r"(?P=indent)\tif data := in\.Raw\(\); in\.Ok\(\) \{\n"
        r"(?P=indent)\t\t(?P<decode>in\.AddError\(\([^)]+\)\.UnmarshalJSON\(data\)\))\n"
        r"(?P=indent)\t\}\n"
        r"(?P=indent)\}"
    )
    return re.sub(
        pattern,
        r"\g<indent>if data := in.Raw(); in.Ok() {\n\g<indent>\t\g<decode>\n\g<indent>}",
        generated,
    )


def generate(package):
    """Добавьте метки DTO на время работы генератора и восстановите исходник."""
    source = ROOT / package / "api.gen.go"
    original = source.read_text()
    models = original.split("// ServerInterface represents", 1)[0].split("// ServerInterface (", 1)[0]
    custom = set(re.findall(r"^func \(\w+ \*?(\w+)\) (?:MarshalJSON|UnmarshalJSON)\(", original, re.M))
    declarations = dict(TYPES.findall(original))
    legacy = (ROOT / "internal/transport/http/api/api.gen.go").read_text()
    legacy_declarations = dict(TYPES.findall(legacy))
    legacy_custom = set(re.findall(r"^func \(\w+ \*?(\w+)\) (?:MarshalJSON|UnmarshalJSON)\(", legacy, re.M))

    def is_object(name, definitions=declarations, marshalers=custom):
        if name in marshalers:
            return False
        declaration = definitions.get(name, "")
        if declaration.startswith("= legacyapi."):
            return is_object(declaration.removeprefix("= legacyapi."), legacy_declarations, legacy_custom)
        if declaration == "struct {":
            return True
        if declaration.startswith("struct{"):
            return False
        return declaration.isidentifier() and is_object(declaration, definitions, marshalers)

    names = {
        name for name in re.findall(r"^type (\w+) ", models, re.M)
        if not name.endswith("Params") and "Multipart" not in name
        and not declarations[name].startswith("=") and is_object(name)
    }
    names.update(
        name for name in declarations
        if name.endswith("JSONResponse") and is_object(name)
    )
    pattern = re.compile(r"^type (\w+) ", re.M)
    annotated = pattern.sub(
        lambda match: "//easyjson:json\n" + match[0] if match[1] in names - custom else match[0],
        original,
    )
    try:
        source.write_text(annotated)
        subprocess.run(
            [os.environ.get("GO", "go"), "tool", "easyjson", "-output_filename",
             "dto_easyjson.go", source.name],
            cwd=source.parent,
            check=True,
        )
    finally:
        source.write_text(original)

    output = source.with_name("dto_easyjson.go")
    generated = preserve_explicit_null(output.read_text())
    # easyjson 0.9.2 пропускает скобки в type assertion для *interface{}.
    generated = re.sub(r"\*(in|out)(\.\w+)\.\(", r"(*\1\2).(", generated)
    # Старый HTTP-декодер принимал имена полей DTO без учёта регистра.
    if "switch key {" in generated:
        generated = generated.replace('import (\n', 'import (\n "strings"\n', 1)
        generated = generated.replace("switch key {", "switch strings.ToLower(key) {")
        generated = re.sub(r'(^\s*case )"([^"\n]+)":', lambda m: m[1] + '"' + m[2].lower() + '":', generated, flags=re.M)
    output.write_text(generated)
    subprocess.run(["gofmt", "-w", str(output)], check=True)


if __name__ == "__main__":
    if len(sys.argv) > 1:
        for filename in sys.argv[1:]:
            path = ROOT / filename
            path.write_text(preserve_explicit_null(path.read_text()))
        sys.exit(0)
    for directory in (
        "internal/transport/http/api",
        "internal/transport/http/identityapi",
        "internal/transport/http/workspaceapi",
        "internal/app/onlineconf/api",
    ):
        generate(directory)
