"""Separate queue content from transport commands; keep all existing entries."""
from alembic import op
import sqlalchemy as sa

revision = 'f519c7e3a842'
down_revision = 'e408b6d2f731'
branch_labels = depends_on = None


def upgrade():
    op.add_column('playback_sessions', sa.Column('queue_version', sa.Integer(), nullable=False, server_default='1'))


def downgrade():
    op.drop_column('playback_sessions', 'queue_version')
