"""Persist opt-in links for source-to-Core playlist updates."""
from alembic import op
import sqlalchemy as sa

revision = 'a6c18e07b924'
down_revision = '9ed5c3a82d41'
branch_labels = depends_on = None


def upgrade():
    op.create_table('source_playlist_links',
        sa.Column('playlist_id', sa.String(36), sa.ForeignKey('playlists.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('owner_id', sa.String(100), nullable=False),
        sa.Column('source_id', sa.String(36), sa.ForeignKey('remote_sources.library_id'), nullable=False),
        sa.Column('external_id', sa.String(500), nullable=False),
        sa.Column('username', sa.String(200), nullable=False),
        sa.Column('configured', sa.Boolean(), nullable=False),
        sa.Column('credential', sa.Text(), nullable=True),
        sa.Column('skip_unmatched', sa.Boolean(), nullable=False),
        sa.Column('source_revision', sa.String(64), nullable=False),
        sa.Column('synced_version', sa.Integer(), nullable=False),
        sa.Column('auto_enabled', sa.Boolean(), nullable=False),
        sa.Column('status', sa.String(30), nullable=False),
        sa.Column('checked_at', sa.String(50), nullable=True),
        sa.Column('error', sa.String(100), nullable=True))
    op.create_index('ix_source_playlist_links_owner_id', 'source_playlist_links', ['owner_id'])
    op.create_index('ix_source_playlist_links_source_id', 'source_playlist_links', ['source_id'])


def downgrade():
    op.drop_index('ix_source_playlist_links_source_id', table_name='source_playlist_links')
    op.drop_index('ix_source_playlist_links_owner_id', table_name='source_playlist_links')
    op.drop_table('source_playlist_links')
