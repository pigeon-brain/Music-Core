"""Durable acknowledgements for offline playlist edits."""
from alembic import op
import sqlalchemy as sa

revision = 'a064dbe27538'
down_revision = 'f953cad16427'
branch_labels = None
depends_on = None


def upgrade():
    op.create_table('playlist_receipts',
        sa.Column('user_id', sa.String(100), primary_key=True),
        sa.Column('operation_id', sa.String(36), primary_key=True),
        sa.Column('request_hash', sa.String(64), nullable=False),
        sa.Column('result', sa.JSON(), nullable=False),
        sa.Column('created_at', sa.String(50), nullable=False))


def downgrade():
    op.drop_table('playlist_receipts')
