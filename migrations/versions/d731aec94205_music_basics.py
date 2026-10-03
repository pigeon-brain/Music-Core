"""Repeat/shuffle state and independent Core likes/ratings."""
from alembic import op
import sqlalchemy as sa

revision = 'd731aec94205'
down_revision = 'c428fc0bfde1'
branch_labels = None
depends_on = None


def upgrade():
    op.add_column('playback_sessions', sa.Column('repeat_mode', sa.String(10), nullable=False, server_default='off'))
    op.add_column('playback_sessions', sa.Column('shuffled', sa.Boolean(), nullable=False, server_default=sa.false()))
    op.add_column('playback_sessions', sa.Column('ordered_ids', sa.JSON(), nullable=False, server_default='[]'))
    op.create_table('core_user_state',
        sa.Column('user_id', sa.String(100), primary_key=True),
        sa.Column('recording_id', sa.String(36), sa.ForeignKey('recordings.id'), primary_key=True),
        sa.Column('values', sa.JSON(), nullable=False),
        sa.Column('version', sa.Integer(), nullable=False))


def downgrade():
    op.drop_table('core_user_state')
    for name in ['ordered_ids', 'shuffled', 'repeat_mode']:
        op.drop_column('playback_sessions', name)
