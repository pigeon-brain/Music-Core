"""JSON dialect storage and future migration contracts."""
import subprocess
import sys

import sqlalchemy as sa
from sqlalchemy.orm import Session, registry
from alembic.autogenerate import render_python_code
from alembic.migration import MigrationContext
from alembic.operations import Operations, ops

from core.models import DialectJSON
from migrations.render import render_item


def test_sqlite_metadata_does_not_import_postgresql():
    source = '''import sys
from sqlalchemy import create_engine
from core.models import Base
engine = create_engine('sqlite://')
Base.metadata.create_all(engine)
assert not any(n.startswith('sqlalchemy.dialects.postgresql') for n in sys.modules)
engine.dispose()
'''
    subprocess.run([sys.executable, '-B', '-c', source], check=True, capture_output=True, text=True)


def test_json_null_and_omitted_default_remain_distinct():
    mapping = registry()
    table = sa.Table('json_contract', mapping.metadata,
        sa.Column('id', sa.Integer, primary_key=True),
        sa.Column('value', DialectJSON(), nullable=True, default=lambda: {'default': True}))
    class Row:
        pass
    mapping.map_imperatively(Row, table)
    engine = sa.create_engine('sqlite://')
    try:
        table.create(engine)
        with Session(engine) as session:
            for ident, value in enumerate([None, sa.JSON.NULL, sa.null(), {'nested': ['가나다', False, None]}], 1):
                row = Row(); row.id = ident; row.value = value; session.add(row)
            row = Row(); row.id = 5; session.add(row)
            session.commit()
            raw = session.connection().exec_driver_sql('SELECT id, value, json_type(value) FROM json_contract ORDER BY id').all()
            assert raw[0][1:] == ('null', 'null') and raw[1][1:] == ('null', 'null')
            assert raw[2][1:] == (None, None)
            assert [row.value for row in session.scalars(sa.select(Row).order_by(table.c.id))] == [
                None, None, None, {'nested': ['가나다', False, None]}, {'default': True}]
    finally:
        mapping.dispose(); engine.dispose()


def test_postgresql_json_comparison_preserves_jsonb_bind_cast():
    from sqlalchemy.dialects import postgresql
    dialect = postgresql.dialect()
    types = [sa.JSON().with_variant(postgresql.JSONB(), 'postgresql'), DialectJSON()]
    statements = []
    for typ in types:
        table = sa.Table('json_contract', sa.MetaData(), sa.Column('value', typ))
        statement = sa.select(table.c.value).where(table.c.value == {'nested': ['가나다', None, False]})
        compiled = statement.compile(dialect=dialect)
        bind = compiled.binds['value_1'].type.dialect_impl(dialect).bind_processor(dialect)
        statements.append((str(compiled), bind(compiled.params['value_1'])))
    assert statements[0] == statements[1] and '::JSONB' in statements[1][0]


def test_migration_renderer_uses_native_types_and_executes_on_sqlite():
    from sqlalchemy.dialects import postgresql
    native = sa.JSON().with_variant(postgresql.JSONB(), 'postgresql')
    table = sa.Table('json_migration_contract', sa.MetaData(),
        sa.Column('id', sa.Integer, primary_key=True), sa.Column('value', DialectJSON()))
    old = sa.Table('json_migration_contract', sa.MetaData(),
        sa.Column('id', sa.Integer, primary_key=True), sa.Column('value', native))
    upgrade = ops.UpgradeOps([ops.CreateTableOp.from_table(table)])
    context = MigrationContext.configure(dialect=postgresql.dialect())
    imports = set()
    def collect(kind, value, context):
        result = render_item(kind, value, context)
        imports.update(context.imports)
        return result
    body = render_python_code(upgrade, render_item=collect, migration_context=context)
    expected = render_python_code(ops.UpgradeOps([ops.CreateTableOp.from_table(old)]), migration_context=context)
    assert body == expected and 'DialectJSON' not in body, (body, expected)
    assert imports == {'from sqlalchemy.dialects import postgresql'}
    assert render_item('column', table.c.value, None) is False
    source = ('from alembic import op\nimport sqlalchemy as sa\n' + '\n'.join(sorted(imports)) +
        '\n\ndef upgrade():\n' + body + '\n\ndef downgrade():\n' + render_python_code(upgrade.reverse(), render_item=collect, migration_context=context))
    namespace = {}; exec(compile(source, '<generated migration>', 'exec'), namespace)
    engine = sa.create_engine('sqlite://')
    try:
        with engine.begin() as connection:
            with Operations.context(MigrationContext.configure(connection)):
                namespace['upgrade']()
            assert isinstance(sa.inspect(connection).get_columns(table.name)[1]['type'], sa.JSON)
            with Operations.context(MigrationContext.configure(connection)):
                namespace['downgrade']()
            assert not sa.inspect(connection).has_table(table.name)
    finally:
        engine.dispose()
