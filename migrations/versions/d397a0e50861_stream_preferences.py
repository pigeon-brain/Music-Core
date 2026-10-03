"""Controller-specific stream quality preferences."""
from alembic import op
import sqlalchemy as sa

revision = 'd397a0e50861'
down_revision = 'c286fdf49750'
branch_labels = depends_on = None


def upgrade():
    op.create_table('stream_preferences',
        sa.Column('owner_id', sa.String(100), primary_key=True),
        sa.Column('profile_id', sa.String(36), primary_key=True),
        sa.Column('version', sa.Integer(), nullable=False),
        sa.Column('preferences', sa.JSON(), nullable=False))


def downgrade():
    op.drop_table('stream_preferences')
