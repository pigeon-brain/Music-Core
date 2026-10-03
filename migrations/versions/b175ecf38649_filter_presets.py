"""Reusable per-user rule documents and retry receipts."""
from alembic import op
import sqlalchemy as sa

revision = 'b175ecf38649'
down_revision = 'a064dbe27538'
branch_labels = None
depends_on = None


def upgrade():
    op.create_table('filter_presets',
        sa.Column('id', sa.String(36), primary_key=True),
        sa.Column('owner_id', sa.String(100), nullable=False),
        sa.Column('name', sa.String(200), nullable=False),
        sa.Column('rule', sa.JSON(), nullable=False),
        sa.Column('version', sa.Integer(), nullable=False))
    op.create_index('ix_filter_presets_owner_id', 'filter_presets', ['owner_id'])
    op.create_table('filter_preset_receipts',
        sa.Column('user_id', sa.String(100), primary_key=True),
        sa.Column('operation_id', sa.String(36), primary_key=True),
        sa.Column('request_hash', sa.String(64), nullable=False),
        sa.Column('result', sa.JSON(), nullable=False),
        sa.Column('created_at', sa.String(50), nullable=False))


def downgrade():
    op.drop_table('filter_preset_receipts')
    op.drop_index('ix_filter_presets_owner_id', 'filter_presets')
    op.drop_table('filter_presets')
