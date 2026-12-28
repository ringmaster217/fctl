# Working on this factory

This directory is an fctl factory: the YAML and Markdown that say which workers `fctl run` uses, what each is told, which model and sandbox it runs in and how its work is delivered. It follows the Open Factory Spec 0.2.0. It is not the code the workers work on; that is the repository listed in factory.yaml.

Before you add or change a file, read:

- `fctl docs authoring`: the directory layout and an example of each kind of file.
- `fctl schema <kind>`: every field a file may have. `fctl schema` lists the kinds.
- `fctl docs`: the other guides, such as blueprints, x-fctl, sandbox, scoring and secrets. A message that points to `docs/<name>.md` means `fctl docs <name>`; you do not need fctl's source.

Do not guess keys or file locations. A file in the wrong place can be ignored without an error.

After each change:

1. Run `fctl validate --strict` and fix every error and warning.
2. Run `fctl validate --explain` and check that the new or changed workers, scorers and stages appear with the settings you intended.

`fctl run` starts agents that cost money and can open pull requests, and `fctl bench run` does the same many times over. Run them only when you are asked to. Never put a token or secret value in a file here: factory files hold secret names only.
