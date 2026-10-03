"""Rebuildable normalized catalog keys and query join indexes."""
from alembic import op
import sqlalchemy as sa
revision = 'f621b983c412'
down_revision = 'c8b472b681fa'
branch_labels = depends_on = None


def upgrade():
    op.add_column('libraries', sa.Column('catalog_revision', sa.Integer(), nullable=False, server_default='1'))
    op.create_table('catalog_index',
        sa.Column('asset_id', sa.String(36), sa.ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('title', sa.Text(), nullable=True), sa.Column('artist', sa.Text(), nullable=True),
        sa.Column('album', sa.Text(), nullable=True), sa.Column('texts', sa.JSON(), nullable=False))
    for field in ('title', 'artist', 'album'):
        op.create_index('ix_catalog_index_' + field, 'catalog_index', [field])
    op.create_table('catalog_user_tags',
        sa.Column('user_id', sa.String(100), primary_key=True),
        sa.Column('recording_id', sa.String(36), sa.ForeignKey('recordings.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('texts', sa.JSON(), nullable=False))
    op.create_index('ix_file_assets_release_track_id', 'file_assets', ['release_track_id'])
    op.create_index('ix_provider_user_state_user_asset', 'provider_user_state', ['user_id', 'asset_id'])
    op.create_index('ix_listen_events_user_recording', 'listen_events', ['user_id', 'recording_id'])


def downgrade():
    op.drop_index('ix_listen_events_user_recording', 'listen_events')
    op.drop_index('ix_provider_user_state_user_asset', 'provider_user_state')
    op.drop_index('ix_file_assets_release_track_id', 'file_assets')
    op.drop_table('catalog_user_tags')
    op.drop_table('catalog_index')
    op.drop_column('libraries', 'catalog_revision')
