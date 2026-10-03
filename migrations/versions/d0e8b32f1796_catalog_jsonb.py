"""Store repeatedly queried metadata in PostgreSQL's parsed JSON representation."""
from alembic import op
import sqlalchemy as sa
from sqlalchemy.dialects.postgresql import JSONB

revision='d0e8b32f1796'
down_revision='c9a742be1058'
branch_labels=None
depends_on=None


def upgrade():
    if op.get_bind().dialect.name=='postgresql':
        op.execute("SET LOCAL lock_timeout = '5s'")
        for table,column in [('provider_user_state','values'),('file_assets','tags')]:
            op.alter_column(table,column,existing_type=sa.JSON(),type_=JSONB(),postgresql_using=f'"{column}"::jsonb',existing_nullable=False)


def downgrade():
    if op.get_bind().dialect.name=='postgresql':
        for table,column in [('provider_user_state','values'),('file_assets','tags')]:
            op.alter_column(table,column,existing_type=JSONB(),type_=sa.JSON(),postgresql_using=f'"{column}"::json',existing_nullable=False)
