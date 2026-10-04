import os
from alembic import context
from sqlalchemy import create_engine, pool
from core.models import Base
from migrations.render import render_item

url = os.environ.get("MUSIC_DATABASE_URL", "sqlite:///.local/migration.db")
if context.is_offline_mode():
    context.configure(url=url, target_metadata=Base.metadata, literal_binds=True, compare_type=True, render_item=render_item)
    with context.begin_transaction():
        context.run_migrations()
else:
    engine = create_engine(url, poolclass=pool.NullPool)
    try:
        with engine.connect() as connection:
            context.configure(connection=connection, target_metadata=Base.metadata, compare_type=True, render_item=render_item)
            with context.begin_transaction():
                context.run_migrations()
    finally:
        engine.dispose()
