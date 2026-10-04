"""Keep generated migrations independent of runtime custom types."""
from core.models import DialectJSON


def render_item(kind, value, autogen_context):
    if kind == 'type' and isinstance(value, DialectJSON):
        autogen_context.imports.add('from sqlalchemy.dialects import postgresql')
        prefix = autogen_context.opts.get('sqlalchemy_module_prefix', 'sa.') or ''
        return (f"{prefix}JSON().with_variant("
                f"postgresql.JSONB(astext_type={prefix}Text()), 'postgresql')")
    return False
