"""Track verified offline originals separately from provider metadata."""
from alembic import op
import sqlalchemy as sa

revision = '9ed5c3a82d41'
down_revision = '062ad8f4b953'
branch_labels = depends_on = None


def upgrade():
    op.create_table('remote_originals',
        sa.Column('asset_id', sa.String(36), sa.ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('source_revision', sa.String(64), nullable=False),
        sa.Column('source_generation', sa.Integer(), nullable=False),
        sa.Column('sha256', sa.String(64), nullable=False),
        sa.Column('size', sa.BigInteger(), nullable=False),
        sa.Column('verified_at', sa.Float(), nullable=False))


def downgrade():
    op.drop_table('remote_originals')
