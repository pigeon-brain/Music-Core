"""User album artwork visibility.

Revision ID: b914ed62c305
Revises: a6c18e07b924
"""
from alembic import op
import sqlalchemy as sa
revision = 'b914ed62c305'
down_revision = 'a6c18e07b924'
branch_labels = None
depends_on = None

def upgrade():
    op.create_table('artwork_states', sa.Column('user_id', sa.String(100), primary_key=True),
        sa.Column('release_id', sa.String(36), sa.ForeignKey('releases.id'), primary_key=True),
        sa.Column('hidden', sa.Boolean(), nullable=False), sa.Column('version', sa.Integer(), nullable=False))

def downgrade():
    op.drop_table('artwork_states')
