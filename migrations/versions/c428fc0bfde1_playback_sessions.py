"""Persistent playback sessions, fenced output leases and command receipts."""
from alembic import op
import sqlalchemy as sa

revision = 'c428fc0bfde1'
down_revision = 'b138097a6c21'
branch_labels = None
depends_on = None


def upgrade():
    op.create_table('playback_sessions',
        sa.Column('id', sa.String(36), primary_key=True),
        sa.Column('owner_id', sa.String(100), nullable=False),
        sa.Column('name', sa.String(200), nullable=False),
        sa.Column('queue', sa.JSON(), nullable=False),
        sa.Column('version', sa.Integer(), nullable=False),
        sa.Column('transport_revision', sa.Integer(), nullable=False),
        sa.Column('seek_revision', sa.Integer(), nullable=False),
        sa.Column('current_entry_id', sa.String(36), nullable=True),
        sa.Column('desired_state', sa.String(20), nullable=False),
        sa.Column('desired_position', sa.Float(), nullable=False),
        sa.Column('playback_id', sa.String(36), nullable=False),
        sa.Column('playback_started_at', sa.String(50), nullable=False),
        sa.Column('listened_seconds', sa.Float(), nullable=False),
        sa.Column('output_id', sa.String(36), nullable=True),
        sa.Column('output_label', sa.String(100), nullable=True),
        sa.Column('output_generation', sa.Integer(), nullable=False),
        sa.Column('lease_digest', sa.String(64), nullable=True),
        sa.Column('lease_until', sa.Float(), nullable=True),
        sa.Column('report_sequence', sa.Integer(), nullable=False),
        sa.Column('reported_entry_id', sa.String(36), nullable=True),
        sa.Column('reported_revision', sa.Integer(), nullable=False),
        sa.Column('reported_state', sa.String(20), nullable=False),
        sa.Column('reported_position', sa.Float(), nullable=False),
        sa.Column('reported_at', sa.Float(), nullable=True),
        sa.Column('reported_error', sa.String(50), nullable=True),
        sa.Column('updated_at', sa.String(50), nullable=False),
        sa.UniqueConstraint('owner_id', 'name'))
    op.create_index('ix_playback_sessions_owner_id', 'playback_sessions', ['owner_id'])
    op.create_table('playback_command_receipts',
        sa.Column('session_id', sa.String(36), sa.ForeignKey('playback_sessions.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('command_id', sa.String(36), primary_key=True),
        sa.Column('request_hash', sa.String(64), nullable=False),
        sa.Column('result', sa.JSON(), nullable=False),
        sa.Column('created_at', sa.String(50), nullable=False))


def downgrade():
    op.drop_table('playback_command_receipts')
    op.drop_index('ix_playback_sessions_owner_id', table_name='playback_sessions')
    op.drop_table('playback_sessions')
