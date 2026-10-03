"""Remote sources retain independent identities; local assets stay unchanged."""
from alembic import op
import sqlalchemy as sa

revision = '062ad8f4b953'
down_revision = 'f519c7e3a842'
branch_labels = depends_on = None


def upgrade():
    op.create_table('remote_sources',
        sa.Column('library_id', sa.String(36), sa.ForeignKey('libraries.id'), primary_key=True),
        sa.Column('kind', sa.String(30), nullable=False),
        sa.Column('url', sa.Text(), nullable=False),
        sa.Column('username', sa.String(200), nullable=False),
        sa.Column('credential', sa.Text(), nullable=False),
        sa.Column('enabled', sa.Boolean(), nullable=False),
        sa.Column('generation', sa.Integer(), nullable=False),
        sa.UniqueConstraint('url', 'username'))
    op.create_table('remote_assets',
        sa.Column('asset_id', sa.String(36), sa.ForeignKey('file_assets.id'), primary_key=True),
        sa.Column('source_id', sa.String(36), sa.ForeignKey('remote_sources.library_id'), nullable=False),
        sa.Column('external_id', sa.String(500), nullable=False),
        sa.Column('revision', sa.String(64), nullable=False),
        sa.Column('cover_id', sa.Text(), nullable=True),
        sa.UniqueConstraint('source_id', 'external_id'))
    op.create_index('ix_remote_assets_source_id', 'remote_assets', ['source_id'])


def downgrade():
    op.drop_table('remote_assets')
    op.drop_table('remote_sources')
