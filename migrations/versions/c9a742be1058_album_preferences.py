"""Account-scoped album likes and half-star ratings."""
from alembic import op
import sqlalchemy as sa
revision='c9a742be1058'
down_revision='a93d257bc019'
branch_labels=None
depends_on=None
def upgrade():
    op.create_table('album_user_state',
        sa.Column('user_id',sa.String(100),primary_key=True),
        sa.Column('release_id',sa.String(36),sa.ForeignKey('releases.id'),primary_key=True),
        sa.Column('values',sa.JSON(),nullable=False),
        sa.Column('version',sa.Integer(),nullable=False))
def downgrade():
    op.drop_table('album_user_state')
